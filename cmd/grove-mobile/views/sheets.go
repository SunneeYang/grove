package views

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mobileui "github.com/egoist/mygo/ui/mobile"
)

func renderAllOverlays(read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	// 1. Standard bottom sheet (Commit, HostSwitch, Branches, Sync, FileMenu, Discard, Pair, etc.)
	// Subscribes ONLY to sheet kind/open/theme/invitation-exclusion — NEVER to read() or text inputs!
	ui.Dynamic(func() {
		p := st.Palette()
		kind := st.Sheet.Get()
		open := st.SheetOpen.Get()
		_ = st.SheetGen.Get()
		hasInv := st.ActiveInvitationID.Get() != 0
		if !open || kind == SheetNone {
			return
		}
		// Strictly mutually exclusive: never render Pair camera sheet while Invitation is active.
		if kind == SheetPair && hasInv {
			return
		}
		renderModalSheet(p, read, act, st, hooks, kind)
	})

	// 2. Invitation verification overlay (mounts once per Invitation ID so inputs keep focus across snapshots)
	ui.Dynamic(func() {
		p := st.Palette()
		invID := st.ActiveInvitationID.Get()
		if invID == 0 {
			return
		}
		renderInvitationOverlay(p, read, act, st, hooks, invID)
	})

	// 3. Causal-bound Reverse AskPass overlay (highest priority, mounts once per Prompt ID, never persisted)
	ui.Dynamic(func() {
		p := st.Palette()
		promptID := st.ActivePromptID.Get()
		if promptID == 0 {
			return
		}
		renderAskPassOverlay(p, read, act, st, promptID)
	})
}

func renderModalSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, kind SheetKind) {
	initState := ui.Untrack(read)
	title := sheetTitle(kind, initState, st)
	// Obtain SafeArea signal WITHOUT calling .Get() inside Dynamic so IME inset animations
	// update padding via reactive style attributes without rebuilding the overlay or losing focus!
	safeArea := ui.Current().SafeArea()
	ui.Overlay(func() {
		// Dimmed backdrop (closes on click, Escape, or Android KeyBack).
		// Reactive Top/Bottom padding keeps the sheet cleanly clear of status bar and IME keyboard.
		ui.Box().Modal().
			OverlayShortcut(0, ui.KeyEscape, st.CloseSheet).
			OverlayShortcut(0, ui.KeyBack, st.CloseSheet).
			OnClick(st.CloseSheet).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.PaddingTop(func() float32 { return safeArea.Get().Top + 12 }),
				s.PaddingBottom(func() float32 { return safeArea.Get().Bottom }),
				s.Background(p.Backdrop), s.Align(s.Center), s.Justify(s.End),
			).
			Children(func() {
				// Sheet surface (absorbs clicks inside; shrinks and scrolls cleanly above IME)
				ui.Column().Role(ui.RoleDialog).Label(title).OnClick(func() {}).
					Style(
						s.Width(s.Fill), s.MaxWidth(480), s.MaxHeight(s.Percent(100)),
						s.Background(p.BgElevated), s.Radius(18, 18, 0, 0),
						s.BorderWidth(1, 1, 0, 1), s.BorderColor(p.BorderStrong),
						s.Padding(8, 16, 16, 16), s.Gap(8), s.Overflow(s.Clip),
					).
					Children(func() {
						// Grabber
						ui.Box().Style(
							s.Width(36), s.Height(4), s.Radius(2), s.Background(p.BorderStrong),
							s.AlignSelf(s.Center), s.NoShrink(true),
						)
						// Header
						ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true)).Children(func() {
							ui.Text(title).Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
							iconBtn(p, icClose, 18, p.TextSecondary, "关闭", false, st.CloseSheet)
						})
						// Local error banner in its own tiny reactive slot so errors never unmount inputs below
						ui.Dynamic(func() {
							if errMsg := st.LocalError.Get(); errMsg != "" {
								ui.Text(errMsg).Style(
									s.Width(s.Fill), s.Padding(8, 10), s.Radius(8),
									s.Background(p.DangerBg), s.FontSize(12.5), s.TextColor(p.Danger), s.NoShrink(true),
								)
							}
						})
						ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 8, 0)).Children(func() {
								renderSheetContent(p, read, act, st, hooks, kind)
							})
						})
					})
			})
	})
}

func sheetTitle(kind SheetKind, state mobile.State, st *UIState) string {
	switch kind {
	case SheetHostSwitch:
		return "选择主机"
	case SheetHostDetail:
		if h := HostByID(state.Hosts, st.SheetHostID); h != nil {
			return HostDisplayName(h)
		}
		return "主机详情"
	case SheetBranches:
		return "分支与工作树"
	case SheetCreateBranch:
		return "新建分支"
	case SheetCreateWorktree:
		return "新建工作树"
	case SheetCommit:
		return "提交改动"
	case SheetSync:
		return "仓库同步操作"
	case SheetFileMenu:
		return "文件操作"
	case SheetDiscardConfirm:
		return "丢弃未暂存改动？"
	case SheetPushConfirm:
		return "确认推送"
	case SheetPullConfirm:
		return "确认快进拉取"
	case SheetRemoveWorktreeConfirm:
		return "移除工作树？"
	case SheetDeleteBranchConfirm:
		return "删除分支？"
	case SheetRemoveHostConfirm:
		return "移除已配对主机？"
	case SheetPair:
		return "配对新电脑"
	case SheetTableOptions:
		return "表格对比选项"
	case SheetRepoActions:
		return "仓库快捷操作"
	default:
		return ""
	}
}

func targetContextCard(p theme.Palette, state mobile.State, target mobile.Target) {
	h := HostByID(state.Hosts, target.Key.HostID)
	repoName := ""
	if state.Target.Key == target.Key && state.Repo.Name != "" {
		repoName = state.Repo.Name
	}
	if repoName == "" {
		repoName, _ = FileBaseAndDir(target.Key.Path)
	}
	branch := target.Branch
	if branch == "" && state.Target.Key == target.Key {
		branch = state.Repo.Branch
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(4), s.Radius(8),
		s.Background(p.HostRemoteSubtle),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			if h != nil {
				hostIcon(h.Meta.OS, h.Meta.Kind).at(15, p.HostRemote)
			}
			hostLabel := HostDisplayName(h)
			if h == nil && target.Key.HostID != "" {
				hostLabel = target.Key.HostID
			}
			ui.Text(hostLabel).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.HostRemote))
		})
		ui.Text(fmt.Sprintf("%s / %s", repoName, branch)).Style(
			s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextPrimary),
		)
	})
	if state.Target.Version != target.Version || state.Target.Key != target.Key {
		ui.Text("提示：远端工作树状态刚刚更新，确认操作将严格校验打开时的版本，避免误改。").Style(
			s.Width(s.Fill), s.Padding(6, 10), s.Radius(6), s.Background(p.BannerWarnBg),
			s.FontSize(11.5), s.TextColor(p.BannerWarnText),
		)
	}
}

func sheetItemRow(p theme.Palette, ic vecIcon, title, sub string, accent, danger, disabled bool, right func(), onClick func()) {
	fg := p.TextPrimary
	icCol := p.TextSecondary
	if accent {
		fg, icCol = p.Accent, p.Accent
	}
	if danger {
		fg, icCol = p.Danger, p.Danger
	}
	ui.ButtonBase().Label(title).Disabled(disabled).OnClick(onClick).
		Style(
			s.Width(s.Fill), s.MinHeight(52), s.Padding(6, 4), s.Gap(10),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			s.Hover(s.Background(p.BgHover)), s.Disabled(s.Opacity(0.42)),
		).
		Children(func() {
			ic.at(18, icCol)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"))
				if sub != "" {
					ui.Text(sub).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			if right != nil {
				right()
			}
		})
}

func renderSheetContent(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, kind SheetKind) {
	// Input-bearing sheets mount their TextInput/TextArea ONCE and isolate dynamic parts in child Dynamic blocks!
	switch kind {
	case SheetCommit:
		renderCommitSheet(p, read, act, st, hooks)
		return
	case SheetCreateBranch:
		renderCreateBranchSheet(p, read, act, st)
		return
	case SheetCreateWorktree:
		renderCreateWorktreeSheet(p, read, act, st)
		return
	case SheetPair:
		renderPairSheet(p, read, act, st, hooks)
		return
	}

	// Non-input sheets react smoothly to live snapshots inside one sheet-scoped Dynamic.
	ui.Dynamic(func() {
		state := read()
		switch kind {
		case SheetHostSwitch:
			renderHostSwitchSheet(p, st, state, act)
		case SheetHostDetail:
			renderHostDetailSheet(p, st, state, act)
		case SheetBranches:
			renderBranchesSheet(p, st, state, act)
		case SheetSync:
			renderSyncSheet(p, st, state, act)
		case SheetFileMenu:
			renderFileMenuSheet(p, st, state, act)
		case SheetDiscardConfirm:
			renderDiscardConfirmSheet(p, read, st, state, act, hooks)
		case SheetPushConfirm:
			renderPushConfirmSheet(p, st, state, act)
		case SheetPullConfirm:
			renderPullConfirmSheet(p, st, state, act)
		case SheetRemoveWorktreeConfirm:
			renderRemoveWorktreeConfirmSheet(p, read, st, state, act, hooks)
		case SheetDeleteBranchConfirm:
			renderDeleteBranchConfirmSheet(p, st, state, act)
		case SheetRemoveHostConfirm:
			renderRemoveHostConfirmSheet(p, st, state, act)
		case SheetTableOptions:
			renderTableOptionsSheet(p, st, state, act)
		case SheetRepoActions:
			renderRepoActionsSheet(p, st, state, act)
		}
	})
}

func renderHostSwitchSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	curScope := st.HostScope.Get()
	sheetItemRow(p, icAllHosts, "全部主机", fmt.Sprintf("共 %d 台电脑", len(state.Hosts)), curScope == "", false, false, func() {
		if curScope == "" {
			icCheck.at(16, p.Accent)
		}
	}, func() {
		st.SelectHostScope("", state, act)
		st.CloseSheet()
	})
	for i := range state.Hosts {
		h := &state.Hosts[i]
		hid := h.Meta.ID
		selected := curScope == hid
		sheetItemRow(p, hostIcon(h.Meta.OS, h.Meta.Kind), HostDisplayName(h), fmt.Sprintf("%s · %d 仓", HostStatusLabel(h), len(h.Repos)), selected, false, false, func() {
			statusDot(p, h.Status)
			if selected {
				icCheck.at(16, p.Accent)
			}
		}, func() {
			st.SelectHostScope(hid, state, act)
			st.CloseSheet()
		})
	}
	sheetItemRow(p, icTabHosts, "管理与配对主机", "", true, false, false, nil, func() {
		prevTab := st.Tab.Peek()
		st.Tab.Set(TabHosts)
		st.FocusDiff.Set(false)
		st.LeaveHistory(prevTab, state, act)
		st.CloseSheet()
	})
}

func renderHostDetailSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	h := HostByID(state.Hosts, st.SheetHostID)
	if h == nil {
		ui.Text("主机已不存在。").Style(s.FontSize(13), s.TextColor(p.TextMuted))
		return
	}
	addr := h.Meta.Address
	if addr == "" {
		addr = h.Config.Address
	}
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		statusDot(p, h.Status)
		ui.Text(HostStatusLabel(h)).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))
	})
	if addr != "" {
		ui.Text(addr).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextMuted))
	}
	if h.LastError != "" {
		ui.Text("错误："+h.LastError).Style(s.FontSize(12), s.TextColor(p.Removed))
	}
	sheetItemRow(p, icTabRepos, "查看这台电脑的仓库", fmt.Sprintf("%d 个仓库", len(h.Repos)), false, false, false, nil, func() {
		st.SelectHostScope(h.Meta.ID, state, act)
		st.CloseSheet()
	})
	sheetItemRow(p, icRefresh, "重新连接", "", false, false, false, nil, func() {
		if act.Reconnect != nil {
			act.Reconnect(h.Meta.ID)
		}
		st.CloseSheet()
	})
	sheetItemRow(p, icSync, "立即扫描仓库", "", false, false, false, nil, func() {
		if act.Refresh != nil {
			act.Refresh(h.Meta.ID)
		}
		st.CloseSheet()
	})
	sheetItemRow(p, icTrash, "移除这台电脑…", "删除本机保存的配对凭证", false, true, false, nil, func() {
		st.OpenSheet(SheetRemoveHostConfirm, st.CapturedTarget)
	})
}

func renderBranchesSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	targetMismatch := state.Target.Key != target.Key
	if targetMismatch {
		ui.Text("当前已切换到其他仓库，请关闭并重新打开目标仓库的分支管理面板。").Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.DangerBg),
			s.FontSize(12.5), s.TextColor(p.Danger),
		)
		secondaryBtn(p, "关闭", false, st.CloseSheet).Style(s.Width(s.Fill))
		return
	}
	writeOff := !state.CanWrite || state.Busy != ""

	// 1. Checked-out Worktrees
	ui.Text("已检出工作树").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	for _, wt := range state.Repo.Worktrees {
		w := wt
		isCurrent := w.Path == target.Key.Path
		bName := w.Branch
		if bName == "" {
			bName = ShortSHA(w.HeadSHA)
		}
		sub := w.Path
		if w.IsDirty {
			sub += " · 有未提交改动"
		}
		if w.Locked {
			sub += " · 已锁定"
		}
		canRemove := !writeOff && !isCurrent && !w.IsMain && !w.IsDirty && !w.Locked
		sheetItemRow(p, icWorktree, bName, sub, isCurrent, false, false, func() {
			if isCurrent {
				icCheck.at(16, p.Accent)
			} else {
				ui.ButtonBase().Label("移除工作树 "+bName).Disabled(!canRemove).OnClick(func() {
					st.SheetWorktreePath = w.Path
					st.SheetBranchName = bName
					st.OpenSheet(SheetRemoveWorktreeConfirm, target)
				}).Style(
					s.MinWidth(MinTouchTarget), s.MinHeight(MinTouchTarget), s.Align(s.Center), s.Justify(s.Center),
					s.Disabled(s.Opacity(0.3)),
				).Children(func() {
					icTrash.at(15, p.Danger)
				})
			}
		}, func() {
			if !isCurrent {
				st.BeginSelect(app.RepoKey{HostID: target.Key.HostID, Path: w.Path}, state, act)
			}
			st.CloseSheet()
		})
	}
	sheetItemRow(p, icPlus, "新建工作树…", "在远端电脑创建独立目录和分支", true, false, writeOff, nil, func() {
		st.WTBranchInput.Set("")
		st.WTPathInput.Set("")
		st.WTNewBranch.Set(true)
		st.OpenSheet(SheetCreateWorktree, target)
	})

	// 2. Local branches (switch / create / safe delete)
	ui.Text("本地分支").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	for _, br := range state.Branches {
		if br.IsRemote {
			continue
		}
		b := br
		sub := ShortSHA(b.HeadSHA)
		if b.Upstream != "" {
			sub += " · " + b.Upstream
		}
		sheetItemRow(p, icBranch, b.Name, sub, b.IsCurrent, false, writeOff && !b.IsCurrent, func() {
			if b.IsCurrent {
				icCheck.at(16, p.Accent)
			} else {
				ui.ButtonBase().Label("删除分支 "+b.Name).Disabled(writeOff).OnClick(func() {
					st.SheetBranchName = b.Name
					st.OpenSheet(SheetDeleteBranchConfirm, target)
				}).Style(
					s.MinWidth(MinTouchTarget), s.MinHeight(MinTouchTarget), s.Align(s.Center), s.Justify(s.Center),
					s.Disabled(s.Opacity(0.3)),
				).Children(func() {
					icTrash.at(15, p.Danger)
				})
			}
		}, func() {
			if !b.IsCurrent && !writeOff && act.Switch != nil {
				act.Switch(target, b.Name)
			}
			st.CloseSheet()
		})
	}
	sheetItemRow(p, icPlus, "基于 HEAD 新建分支…", "", true, false, writeOff, nil, func() {
		st.BranchNameInput.Set("")
		st.OpenSheet(SheetCreateBranch, target)
	})
}

func renderCreateBranchSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	ui.Dynamic(func() {
		targetContextCard(p, read(), target)
	})
	// Stable TextInput mounted once for the sheet lifetime.
	ui.TextInput(st.BranchNameInput).Placeholder("输入新分支名，例如 feat/mobile-fix").Label("新分支名称").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Dynamic(func() {
		state := read()
		name := strings.TrimSpace(st.BranchNameInput.Get())
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || name == ""
		primaryBtn(p, "创建分支", disabled, func() {
			if act.CreateBranch != nil {
				act.CreateBranch(target, name)
			}
			st.CloseSheet()
		}).Style(s.Width(s.Fill))
	})
}

func renderCreateWorktreeSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	ui.Dynamic(func() {
		targetContextCard(p, read(), target)
	})
	// Stable TextInputs mounted once for the sheet lifetime.
	ui.TextInput(st.WTBranchInput).Placeholder("分支名，例如 feat/wt-test").Label("工作树分支名").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.TextInput(st.WTPathInput).Placeholder("远端工作树路径（留空则按默认命名）").Label("远端工作树路径").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text("同时新建分支").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
		mobileui.Switch(st.WTNewBranch, "同时新建分支")
	})
	ui.Dynamic(func() {
		state := read()
		br := strings.TrimSpace(st.WTBranchInput.Get())
		wtPath := strings.TrimSpace(st.WTPathInput.Get())
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || br == ""
		primaryBtn(p, "创建工作树", disabled, func() {
			if act.CreateWorktree != nil {
				act.CreateWorktree(target, br, wtPath, st.WTNewBranch.Peek())
			}
			st.CloseSheet()
		}).Style(s.Width(s.Fill))
	})
}

func renderCommitSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	target := st.CapturedTarget

	// 1. Dynamic context & staged file summary (above stable editor)
	ui.Dynamic(func() {
		state := read()
		targetContextCard(p, state, target)

		var stagedNames []string
		for _, c := range state.Changes {
			if c.Staged == nil {
				continue
			}
			base, _ := FileBaseAndDir(c.Path)
			if c.Unstaged != nil {
				base += "（部分）"
			}
			stagedNames = append(stagedNames, base)
		}
		unstagedHunks, hunksKnown := CountUnstagedHunks(state.Changes)
		unstagedFiles := CountUnstagedFiles(state.Changes)

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(fmt.Sprintf("已暂存 %d 个文件", len(stagedNames))).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			if hunksKnown && unstagedHunks > 0 {
				ui.Text(fmt.Sprintf("另有 %d 段不会提交", unstagedHunks)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			} else if unstagedFiles > 0 {
				ui.Text(fmt.Sprintf("另有 %d 个文件未暂存", unstagedFiles)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}
		})
		if len(stagedNames) > 0 {
			ui.Text(strings.Join(stagedNames, "、")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
		}
	})

	// 2. Stable per-worktree commit message TextArea: mounted ONCE and NEVER rebuilt on keystroke or snapshot!
	ui.TextArea(st.DraftText).Placeholder("填写提交说明…").OnChange(func() {
		st.SaveDraft(target.Key, st.DraftText.Peek())
	}).Label("提交说明").Style(
		s.Width(s.Fill), s.MinHeight(86), s.Padding(10, 12), s.Radius(8),
		s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary),
	)

	// 3. Dynamic character counter, switches, target summary, and submit button (below stable editor)
	ui.Dynamic(func() {
		state := read()
		h := HostByID(state.Hosts, target.Key.HostID)
		hostName := HostDisplayName(h)
		stagedCount := CountStagedFiles(state.Changes)

		draft := st.DraftText.Get()
		firstLine := draft
		if nl := strings.IndexByte(draft, '\n'); nl >= 0 {
			firstLine = draft[:nl]
		}
		firstLen := utf8.RuneCountInString(firstLine)
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			if firstLen > 50 {
				ui.Text("建议缩短首行（超过 50 字）").Style(s.FontSize(12), s.TextColor(p.Modified))
			} else {
				ui.Text("首行字数").Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}
			ui.Text(fmt.Sprintf("%d / 50", firstLen)).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
		})

		// Amend switch
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(46), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.BorderWidth(1, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text("修改上次提交 (Amend)").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
			mobileui.Switch(st.CommitAmend, "修改上次提交")
		})

		// Push opt-in (default OFF; disabled when behind, amend, or !CanPush!)
		amend := st.CommitAmend.Get()
		pushDisabled := !state.CanPush || state.Repo.Behind > 0 || amend
		pushOn := st.CommitPush.Get() && !pushDisabled
		upstream := state.Upstream
		if upstream == "" {
			upstream = "origin/" + target.Branch
		}

		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(46), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text("同时推送到远端").Style(s.FontSize(14), s.TextColor(func() s.Color {
				if pushDisabled {
					return p.TextMuted
				}
				return p.TextPrimary
			}))
			ui.Box().Disabled(pushDisabled).Style(s.Disabled(s.Opacity(0.4))).Children(func() {
				mobileui.Switch(st.CommitPush, "同时推送到远端")
			})
		})

		// Clear target & total commits summary
		var summary string
		switch {
		case pushOn:
			totalPush := state.Repo.Ahead + 1
			if state.Repo.Ahead > 0 {
				summary = fmt.Sprintf("推送至 %s · 共 %d 个提交（含此前未推送的 %d 个）。", upstream, totalPush, state.Repo.Ahead)
			} else {
				summary = fmt.Sprintf("推送至 %s · 共 1 个提交。", upstream)
			}
		case state.Repo.Behind > 0:
			summary = fmt.Sprintf("当前分支落后 %d 个提交，拉取前仅可本地提交，已禁止推送。", state.Repo.Behind)
		case amend:
			summary = fmt.Sprintf("Amend 修改 %s 上的最近一次提交，默认不推送（避免隐式强推）。", hostName)
		case !state.CanPush:
			summary = fmt.Sprintf("保存在 %s 的仓库中（当前无可用推送上游或受限）。", hostName)
		default:
			summary = fmt.Sprintf("仅保存在 %s 的仓库中，不推送到 %s。", hostName, upstream)
		}
		ui.Text(summary).Style(s.FontSize(12.5), s.TextColor(p.TextSecondary))

		trimmed := strings.TrimSpace(draft)
		canSubmit := state.CanWrite && state.Busy == "" && state.Target.Key == target.Key &&
			trimmed != "" && (stagedCount > 0 || amend) && (!pushOn || (state.CanPush && state.Repo.Behind == 0))
		btnText := "仅提交到 " + hostName
		if pushOn {
			btnText = "提交并推送 · " + hostName
		} else if amend {
			btnText = "修改提交 · " + hostName
		}
		primaryBtn(p, btnText, !canSubmit, func() {
			hooks.light()
			msg := strings.TrimSpace(st.DraftText.Peek())
			if msg == "" {
				return
			}
			st.RecordSubmittedCommit(target, msg)
			if act.Commit != nil {
				act.Commit(target, msg, amend, pushOn)
			}
		}).Style(s.Width(s.Fill))
	})
}

func renderSyncSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	upstream := state.Upstream
	if upstream == "" {
		upstream = "origin/" + target.Branch
	}
	ui.Text(fmt.Sprintf("相对 %s：领先 %d 个提交，落后 %d 个提交", upstream, state.Repo.Ahead, state.Repo.Behind)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)

	writeOff := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key
	pullDisabled := writeOff || state.Repo.Behind == 0 || len(state.Changes) > 0 || state.Repo.Ahead > 0
	pushDisabled := writeOff || !state.CanPush || state.Repo.Ahead == 0 || state.Repo.Behind > 0

	sheetItemRow(p, icFetch, "获取远端状态 · Fetch", "更新远端分支引用，不改工作区", false, false, writeOff, nil, func() {
		if act.Fetch != nil {
			act.Fetch(target)
		}
		st.CloseSheet()
	})
	pullSub := "仅快进拉取，避免产生合并冲突"
	if len(state.Changes) > 0 {
		pullSub = "工作区有未提交改动，无法快进拉取"
	} else if state.Repo.Ahead > 0 && state.Repo.Behind > 0 {
		pullSub = "分支已分叉，不支持仅快进拉取"
	} else if state.Repo.Behind == 0 {
		pullSub = "已是最新，无需拉取"
	}
	sheetItemRow(p, icPull, fmt.Sprintf("仅快进拉取 %d 个提交 · Pull FF", state.Repo.Behind), pullSub, false, false, pullDisabled, nil, func() {
		st.OpenSheet(SheetPullConfirm, target)
	})

	pushSub := fmt.Sprintf("推送至 %s", upstream)
	if state.Repo.Behind > 0 {
		pushSub = "分支落后远端，拉取前禁止推送"
	} else if !state.CanPush {
		pushSub = "当前离线或无推送上游"
	} else if state.Repo.Ahead == 0 {
		pushSub = "没有待推送的提交"
	}
	sheetItemRow(p, icPush, fmt.Sprintf("推送 %d 个提交 · Push", state.Repo.Ahead), pushSub, false, false, pushDisabled, nil, func() {
		st.OpenSheet(SheetPushConfirm, target)
	})
	sheetItemRow(p, icBranch, "分支与工作树管理", "", false, false, false, nil, func() {
		st.OpenSheet(SheetBranches, target)
	})
	if h := HostByID(state.Hosts, target.Key.HostID); h != nil {
		sheetItemRow(p, icTabHosts, "主机连接详情", HostDisplayName(h)+" · "+HostStatusLabel(h), false, false, false, nil, func() {
			st.SheetHostID = h.Meta.ID
			st.OpenSheet(SheetHostDetail, target)
		})
	}
}

func renderPushConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	hostName := HostDisplayName(HostByID(state.Hosts, target.Key.HostID))
	upstream := state.Upstream
	if upstream == "" {
		upstream = "origin/" + target.Branch
	}
	ui.Text(fmt.Sprintf("确认将 %s 上全部 %d 个未推送提交推送至 %s？", hostName, state.Repo.Ahead, upstream)).Style(
		s.FontSize(13.5), s.TextColor(p.TextPrimary),
	)
	disabled := !state.CanWrite || !state.CanPush || state.Busy != "" || state.Target.Key != target.Key || state.Repo.Behind > 0 || state.Repo.Ahead == 0
	primaryBtn(p, "确认推送 · "+hostName, disabled, func() {
		if act.Push != nil {
			act.Push(target)
		}
		st.CloseSheet()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderPullConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	hostName := HostDisplayName(HostByID(state.Hosts, target.Key.HostID))
	upstream := state.Upstream
	if upstream == "" {
		upstream = "origin/" + target.Branch
	}
	ui.Text(fmt.Sprintf("从 %s 仅快进拉取 %d 个提交，更新 %s 上的工作区？", upstream, state.Repo.Behind, hostName)).Style(
		s.FontSize(13.5), s.TextColor(p.TextPrimary),
	)
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || state.Repo.Behind == 0 || len(state.Changes) > 0 || state.Repo.Ahead > 0
	primaryBtn(p, "确认拉取 · "+hostName, disabled, func() {
		if act.PullFF != nil {
			act.PullFF(target)
		}
		st.CloseSheet()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderFileMenuSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	filePath := st.SheetFilePath
	targetContextCard(p, state, target)
	ui.Text(filePath).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextPrimary))

	c, _, ok := ChangeByPath(state.Changes, filePath)
	allStaged := ok && c.Staged != nil && c.Unstaged == nil
	writeOff := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key

	stageLabel := "暂存整个文件"
	if allStaged {
		stageLabel = "取消暂存文件"
	} else if ok && c.Staged != nil {
		stageLabel = "暂存其余未暂存改动"
	}
	sheetItemRow(p, icCheck, stageLabel, "", false, false, writeOff || !ok, nil, func() {
		if act.Stage != nil {
			act.Stage(target, filePath, allStaged)
		}
		st.CloseSheet()
	})

	canDiscard, discardReason := CanDiscardChange(state, c)
	if state.Target.Key != target.Key {
		canDiscard = false
		discardReason = "当前已切换到其他仓库。"
	} else if !ok {
		canDiscard = false
		discardReason = "文件已不在当前改动列表中。"
	}
	sheetItemRow(p, icTrash, "丢弃未暂存改动…", discardReason, false, true, !canDiscard, nil, func() {
		st.SheetFilePath = filePath
		st.OpenSheet(SheetDiscardConfirm, target)
	})
}

func renderDiscardConfirmSheet(p theme.Palette, read func() mobile.State, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	// Capture immutable confirmation context at render/open; never substitute newer Target or mutable field!
	capturedTarget := st.CapturedTarget
	capturedPath := st.SheetFilePath

	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	c, _, ok := ChangeByPath(state.Changes, capturedPath)
	canDiscard, reason := CanDiscardChange(state, c)
	if state.Target.Key != capturedTarget.Key {
		canDiscard = false
		reason = "目标仓库已切换，请重新打开确认面板。"
	}

	ui.Text(capturedPath).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
	if !ok || !canDiscard {
		ui.Text("已禁用："+reason).Style(s.FontSize(13), s.TextColor(p.Danger))
		secondaryBtn(p, "关闭", false, st.CloseSheet).Style(s.Width(s.Fill))
		return
	}

	impact := "将永久丢弃该文件的未暂存改动，此操作无法撤销。"
	if c.Staged != nil {
		impact = "仅丢弃未暂存改动，已暂存的部分会保留。此操作无法撤销。"
	}
	ui.Text(impact).Style(s.FontSize(13), s.TextColor(p.TextSecondary))

	bioRequired := st.BiometricForDanger.Get()
	bioUnavailable := bioRequired && hooks.AuthenticateBiometric == nil
	if bioUnavailable {
		ui.Text("已开启生物识别保护，但当前设备不支持生物识别，已禁用该危险操作。").Style(s.FontSize(12), s.TextColor(p.Danger))
	}
	pending := st.ConfirmPending.Get()
	btnLabel := "确认丢弃 · " + hostName
	if pending {
		btnLabel = "等待生物识别验证…"
	}

	dangerBtn(p, btnLabel, !canDiscard || bioUnavailable || pending, func() {
		runDiscard := func() {
			cur := ui.Untrack(read)
			if cur.Target.Key != capturedTarget.Key || !cur.CanWrite || cur.Busy != "" {
				st.LocalError.Set("目标仓库状态已变化，已中止丢弃操作。")
				return
			}
			hooks.light()
			if act.Discard != nil {
				act.Discard(capturedTarget, capturedPath)
			}
			st.CloseSheet()
		}
		if bioRequired && hooks.AuthenticateBiometric != nil {
			token := st.BeginConfirm(capturedTarget.Key)
			if token == 0 {
				return
			}
			hooks.AuthenticateBiometric("确认丢弃 "+hostName+" 上的未暂存改动", func(err error) {
				if !st.ConsumeConfirm(token, capturedTarget.Key) {
					return
				}
				if err != nil {
					st.LocalError.Set("生物识别验证未通过：" + err.Error())
					return
				}
				runDiscard()
			})
			return
		}
		runDiscard()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderRemoveWorktreeConfirmSheet(p theme.Palette, read func() mobile.State, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	// Capture immutable confirmation context; never substitute newer Target or mutable path!
	capturedTarget := st.CapturedTarget
	capturedWTPath := st.SheetWorktreePath
	capturedBranch := st.SheetBranchName

	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Text(fmt.Sprintf("确认移除 %s 上的工作树「%s」？\n路径：%s\n仅移除干净的非当前工作树目录，不删除分支。", hostName, capturedBranch, capturedWTPath)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	bioRequired := st.BiometricForDanger.Get()
	bioUnavailable := bioRequired && hooks.AuthenticateBiometric == nil
	if bioUnavailable {
		ui.Text("已开启生物识别保护，但当前设备不支持生物识别，已禁用该危险操作。").Style(s.FontSize(12), s.TextColor(p.Danger))
	}
	pending := st.ConfirmPending.Get()
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key || bioUnavailable || pending
	btnLabel := "确认移除 · " + hostName
	if pending {
		btnLabel = "等待生物识别验证…"
	}

	dangerBtn(p, btnLabel, disabled, func() {
		run := func() {
			cur := ui.Untrack(read)
			if cur.Target.Key != capturedTarget.Key || !cur.CanWrite || cur.Busy != "" {
				st.LocalError.Set("目标仓库状态已变化，已中止移除工作树。")
				return
			}
			if act.RemoveWorktree != nil {
				act.RemoveWorktree(capturedTarget, capturedWTPath)
			}
			st.CloseSheet()
		}
		if bioRequired && hooks.AuthenticateBiometric != nil {
			token := st.BeginConfirm(capturedTarget.Key)
			if token == 0 {
				return
			}
			hooks.AuthenticateBiometric("确认移除工作树 "+capturedBranch, func(err error) {
				if !st.ConsumeConfirm(token, capturedTarget.Key) {
					return
				}
				if err != nil {
					st.LocalError.Set("生物识别验证未通过：" + err.Error())
					return
				}
				run()
			})
			return
		}
		run()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderDeleteBranchConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	capturedBranch := st.SheetBranchName
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Text(fmt.Sprintf("确认安全删除 %s 上的本地分支「%s」？（仅删除已合并分支，不强删。）", hostName, capturedBranch)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	dangerBtn(p, "确认删除分支 · "+hostName, !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key, func() {
		if act.DeleteBranch != nil {
			act.DeleteBranch(capturedTarget, capturedBranch)
		}
		st.CloseSheet()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderRemoveHostConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedHostID := st.SheetHostID
	h := HostByID(state.Hosts, capturedHostID)
	name := HostDisplayName(h)
	ui.Text(fmt.Sprintf("确认从本机移除已配对主机「%s」？移除后需重新扫码配对才能访问其仓库。", name)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	dangerBtn(p, "确认移除 · "+name, false, func() {
		if act.RemoveHost != nil {
			act.RemoveHost(capturedHostID)
		}
		st.CloseSheet()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "取消", false, st.CloseSheet).Style(s.Width(s.Fill))
}

func renderPairSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	// Start live camera QR scanner ONCE per Pair sheet session; strictly blocked when suspended or Invitation active.
	if st.scanner == nil && !st.scannerFailed && !st.suspended &&
		st.Sheet.Peek() == SheetPair && st.SheetOpen.Peek() &&
		st.ActiveInvitationID.Peek() == 0 && hooks.StartQRScanner != nil {
		st.scannerSeq++
		mySeq := st.scannerSeq
		sc, err := hooks.StartQRScanner(func(code string) {
			// Reject stale/late scan callbacks after scanner stopped, sheet closed, suspended, or invitation open.
			if st.scannerSeq != mySeq || st.suspended ||
				st.Sheet.Peek() != SheetPair || !st.SheetOpen.Peek() ||
				st.ActiveInvitationID.Peek() != 0 {
				return
			}
			trimmed := strings.TrimSpace(code)
			if !strings.HasPrefix(strings.ToLower(trimmed), "grove-pair://") {
				return
			}
			// Immediately destroy camera and close Pair sheet before triggering Preview (mutual exclusion).
			st.StopScanner()
			st.CloseSheet()
			if act.Preview != nil {
				act.Preview(trimmed)
			}
		})
		if err != nil || sc == nil {
			st.scannerFailed = true
		} else {
			st.scanner = sc
		}
	}

	if st.scanner != nil {
		ui.Box().Style(
			s.Width(s.Fill), s.Height(220), s.Radius(12), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(p.Accent), s.Background(p.BgInput),
		).Children(func() {
			st.scanner.Render()
		})
		ui.Text("将取景框对准电脑端 Grove 设置中的配对二维码。").Style(s.FontSize(12.5), s.TextColor(p.TextSecondary), s.TextAlign(s.Center))
	} else {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(18, 12), s.Gap(8), s.Radius(10),
			s.Background(p.BgInput), s.Align(s.Center),
		).Children(func() {
			icQRScan.at(40, p.Accent)
			ui.Text("扫描电脑端二维码或粘贴邀请串").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
			ui.Text("在电脑 Grove「主机与共享」生成 120 秒有效的 grove-pair:// 邀请。").Style(s.FontSize(12), s.TextColor(p.TextMuted), s.TextAlign(s.Center))
		})
	}

	ui.Text("粘贴邀请串（兜底入口）").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	// Stable TextInput mounted once for the sheet lifetime!
	ui.TextInput(st.PairURIInput).Placeholder("grove-pair://host:port?fp=...&s=...").Label("配对邀请串").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))

	ui.Dynamic(func() {
		uri := strings.TrimSpace(st.PairURIInput.Get())
		primaryBtn(p, "解析配对邀请", uri == "", func() {
			val := strings.TrimSpace(st.PairURIInput.Peek())
			if !strings.HasPrefix(strings.ToLower(val), "grove-pair://") {
				st.LocalError.Set("邀请串必须以 grove-pair:// 开头。")
				return
			}
			st.PairURIInput.Set("")
			st.CloseSheet()
			if act.Preview != nil {
				act.Preview(val)
			}
		}).Style(s.Width(s.Fill))
	})
}

func renderInvitationOverlay(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, invID uint64) {
	initState := ui.Untrack(read)
	if initState.Invitation == nil || initState.Invitation.ID != invID {
		return
	}
	invAddr := initState.Invitation.Address
	invFP := initState.Invitation.Fingerprint

	cancel := func() {
		st.HostNameInput.Set("")
		st.HostRootsInput.Set("")
		if act.Preview != nil {
			act.Preview("")
		}
	}
	safeArea := ui.Current().SafeArea()
	ui.Overlay(func() {
		ui.Box().Modal().
			OverlayShortcut(0, ui.KeyEscape, cancel).
			OverlayShortcut(0, ui.KeyBack, cancel).
			OnClick(cancel).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.PaddingTop(func() float32 { return safeArea.Get().Top + 12 }),
				s.PaddingBottom(func() float32 { return safeArea.Get().Bottom }),
				s.Background(p.Backdrop), s.Align(s.Center), s.Justify(s.End),
			).
			Children(func() {
				ui.Column().Role(ui.RoleDialog).Label("核对电脑指纹").OnClick(func() {}).
					Style(
						s.Width(s.Fill), s.MaxWidth(480), s.MaxHeight(s.Percent(100)),
						s.Background(p.BgElevated), s.Radius(18, 18, 0, 0),
						s.BorderWidth(1, 1, 0, 1), s.BorderColor(p.BorderStrong),
						s.Padding(12, 16, 16, 16), s.Gap(8), s.Overflow(s.Clip),
					).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true)).Children(func() {
							ui.Text("核对电脑指纹").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
							iconBtn(p, icClose, 18, p.TextSecondary, "取消配对", false, cancel)
						})
						ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 8, 0)).Children(func() {
								ui.Text("确认以下地址和证书指纹与电脑端一致后再建立 Ed25519 mTLS 连接。").Style(s.FontSize(13), s.TextColor(p.TextSecondary))
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(4), s.Radius(8), s.Background(p.HostRemoteSubtle)).Children(func() {
									ui.Text("远端地址").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(p.HostRemote))
									ui.Text(invAddr).Style(s.Font(theme.FontMono), s.FontSize(13), s.TextColor(p.TextPrimary))
								})
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8), s.Background(p.BgInput)).Children(func() {
									ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
										icShieldCheck.at(16, p.Accent)
										ui.Text("SHA-256 证书指纹").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
									})
									ui.Text(FormatFingerprint(invFP)).Style(s.Width(s.Fill), s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
								})
								// Stable TextInputs mounted once per invitation ID (never destroyed on snapshot or IME inset changes!)
								ui.TextInput(st.HostNameInput).Placeholder("主机显示名称（选填，默认取地址）").Label("主机显示名称").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
								ui.TextInput(st.HostRootsInput).Placeholder("共享目录（选填，逗号分隔，留空用电脑默认）").Label("共享目录").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))
								ui.Dynamic(func() {
									state := read()
									primaryBtn(p, "确认配对", state.Busy != "", func() {
										hooks.light()
										var roots []string
										for _, part := range strings.Split(st.HostRootsInput.Peek(), ",") {
											if r := strings.TrimSpace(part); r != "" {
												roots = append(roots, r)
											}
										}
										name := strings.TrimSpace(st.HostNameInput.Peek())
										st.HostNameInput.Set("")
										st.HostRootsInput.Set("")
										if act.Pair != nil {
											act.Pair(invID, name, roots)
										}
									}).Style(s.Width(s.Fill))
								})
								secondaryBtn(p, "取消", false, cancel).Style(s.Width(s.Fill))
							})
						})
					})
			})
	})
}

func renderAskPassOverlay(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, promptID uint64) {
	initState := ui.Untrack(read)
	if initState.Prompt == nil || initState.Prompt.ID != promptID {
		return
	}
	prompt := *initState.Prompt

	cancel := func() {
		st.AskPassInput.Set("")
		if act.Answer != nil {
			act.Answer(promptID, "", true)
		}
	}
	submit := func() {
		val := st.AskPassInput.Peek()
		st.AskPassInput.Set("")
		if act.Answer != nil {
			act.Answer(promptID, val, false)
		}
	}
	origin := prompt.HostName
	if origin == "" {
		origin = prompt.HostID
	}
	if prompt.Action != "" {
		origin += " · " + prompt.Action
	}

	safeArea := ui.Current().SafeArea()
	ui.Overlay(func() {
		ui.Box().Modal().
			OverlayShortcut(0, ui.KeyEscape, cancel).
			OverlayShortcut(0, ui.KeyBack, cancel).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.PaddingTop(func() float32 { return safeArea.Get().Top + 12 }),
				s.PaddingBottom(func() float32 { return safeArea.Get().Bottom }),
				s.Background(p.Backdrop), s.Align(s.Center), s.Justify(s.End),
			).
			Children(func() {
				ui.Column().Role(ui.RoleDialog).Label("远端凭据请求").OnClick(func() {}).
					Style(
						s.Width(s.Fill), s.MaxWidth(480), s.MaxHeight(s.Percent(100)),
						s.Background(p.BgElevated), s.Radius(18, 18, 0, 0),
						s.BorderWidth(1, 1, 0, 1), s.BorderColor(p.BannerWarnBorder),
						s.Padding(14, 16, 16, 16), s.Gap(8), s.Overflow(s.Clip),
					).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true)).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								icLock.at(16, p.Modified)
								pillBadge(p, origin, p.BannerWarnText, p.BannerWarnBg)
							})
							iconBtn(p, icClose, 18, p.TextSecondary, "取消凭据请求", false, cancel)
						})
						ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 8, 0)).Children(func() {
								ui.Text("远端 Git 凭据验证").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
								ui.Text(prompt.Text).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextSecondary))
								// Stable TextInput mounted once per prompt ID (never loses focus on snapshot or IME inset changes!)
								ui.TextInput(st.AskPassInput).Password(prompt.Secret).Placeholder("输入凭据（直达远端，绝不落盘）").
									OnSubmit(submit).Label("远端凭据").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
								primaryBtn(p, "提交凭据", false, submit).Style(s.Width(s.Fill))
								secondaryBtn(p, "取消", false, cancel).Style(s.Width(s.Fill))
							})
						})
					})
			})
	})
}

func renderTableOptionsSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	if state.Diff == nil || state.Diff.Table == nil {
		return
	}
	table := state.Diff.Table
	if len(table.Sheets) > 1 {
		ui.Text("工作表").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
		curSheet := st.TableSheet.Get()
		for _, sh := range table.Sheets {
			name := sh.Name
			selected := curSheet == name || (curSheet == "" && sh.Name == table.Sheets[0].Name)
			sheetItemRow(p, icFile, name, fmt.Sprintf("+%d −%d ~%d", sh.Added, sh.Removed, sh.Modified), selected, false, false, func() {
				if selected {
					icCheck.at(16, p.Accent)
				}
			}, func() {
				st.TableSheet.Set(name)
				st.CloseSheet()
			})
		}
	}

	ui.Text("表头格式").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	curFmt := state.Options.Format
	if curFmt == "" {
		curFmt = "auto"
	}
	for _, f := range app.TableFormats {
		opt := f
		selected := curFmt == opt.Value
		sheetItemRow(p, icFile, opt.Title, opt.Value, selected, false, false, func() {
			if selected {
				icCheck.at(16, p.Accent)
			}
		}, func() {
			if act.ShowFile != nil {
				next := state.Options
				next.Format = opt.Value
				act.ShowFile(state.Target, state.File, next)
			}
			st.CloseSheet()
		})
	}

	if len(table.Sheets) > 0 && len(table.Sheets[0].Columns) > 0 {
		ui.Text("主键列与对齐方式").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
		sheetItemRow(p, icCheck, "按行号对齐（忽略主键）", "", state.Options.AlignByRow, false, false, func() {
			if state.Options.AlignByRow {
				icCheck.at(16, p.Accent)
			}
		}, func() {
			if act.ShowFile != nil {
				next := state.Options
				next.AlignByRow = !next.AlignByRow
				act.ShowFile(state.Target, state.File, next)
			}
			st.CloseSheet()
		})
		for _, col := range table.Sheets[0].Columns {
			colName := col.Name
			if colName == "" {
				continue
			}
			isKey := !state.Options.AlignByRow && (len(state.Options.Keys) > 0 && state.Options.Keys[0] == colName || (len(state.Options.Keys) == 0 && table.Sheets[0].KeyColumn == colName))
			sheetItemRow(p, icBranch, "主键："+colName, "", isKey, false, false, func() {
				if isKey {
					icCheck.at(16, p.Accent)
				}
			}, func() {
				if act.ShowFile != nil {
					next := state.Options
					next.AlignByRow = false
					next.Keys = []string{colName}
					act.ShowFile(state.Target, state.File, next)
				}
				st.CloseSheet()
			})
		}
	}
}

func renderRepoActionsSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	key := st.SheetRepoKey
	h := HostByID(state.Hosts, key.HostID)
	hostOnline := HostIsOnline(h)
	ctx := ui.Current()
	isPinned := state.Pinned[key]
	pinLabel := "置顶仓库"
	if isPinned {
		pinLabel = "取消置顶"
	}

	// Explicit host + path card so same-name repos on different hosts are unambiguous.
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(8, 10), s.Gap(3), s.Radius(8), s.Background(p.HostRemoteSubtle),
	).Children(func() {
		ui.Text(HostDisplayName(h)).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.HostRemote))
		ui.Text(key.Path).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
	})

	isCurrent := state.Target.Key == key && !state.Loading
	fetchDisabled := !hostOnline || state.Busy != "" || (isCurrent && !state.CanWrite)
	pullDisabled := !hostOnline || state.Busy != "" || (isCurrent && (!state.CanWrite || state.Repo.Behind == 0 || len(state.Changes) > 0 || state.Repo.Ahead > 0))

	sheetItemRow(p, icPin, pinLabel, "", isPinned, false, false, nil, func() {
		if act.Pin != nil {
			act.Pin(key)
		}
		st.CloseSheet()
	})
	sheetItemRow(p, icFetch, "打开并获取远端状态 · Fetch", "切换到目标仓库后立即执行 Fetch", false, false, fetchDisabled, nil, func() {
		if isCurrent {
			if act.Fetch != nil {
				act.Fetch(state.Target)
			}
		} else if st.BeginSelect(key, state, act) {
			st.pendingRepo = pendingRepoAction{kind: pendingRepoFetch, key: key}
		}
		st.CloseSheet()
	})
	pullSub := "切换到目标仓库后确认并仅快进拉取"
	if !hostOnline {
		pullSub = "目标主机当前离线"
	} else if isCurrent && len(state.Changes) > 0 {
		pullSub = "工作区有未提交改动，无法快进拉取"
	} else if isCurrent && state.Repo.Ahead > 0 && state.Repo.Behind > 0 {
		pullSub = "分支已分叉，不支持仅快进拉取"
	} else if isCurrent && state.Repo.Behind == 0 {
		pullSub = "已是最新，无需拉取"
	}
	sheetItemRow(p, icPull, "打开并仅快进拉取 · Pull FF", pullSub, false, false, pullDisabled, nil, func() {
		if isCurrent {
			st.OpenSheet(SheetPullConfirm, state.Target)
		} else {
			if st.BeginSelect(key, state, act) {
				st.pendingRepo = pendingRepoAction{kind: pendingRepoPullFF, key: key}
			}
			st.CloseSheet()
		}
	})
	sheetItemRow(p, icWorktree, "管理分支与工作树…", "加载目标仓库最新快照后打开分支面板", false, false, false, nil, func() {
		if isCurrent {
			st.OpenSheet(SheetBranches, state.Target)
		} else {
			if st.BeginSelect(key, state, act) {
				st.pendingRepo = pendingRepoAction{kind: pendingRepoBranches, key: key}
			}
			st.CloseSheet()
		}
	})
	sheetItemRow(p, icCopy, "复制远端路径", key.Path, false, false, false, nil, func() {
		ctx.WriteClipboard(key.Path)
		st.LocalToast.Set("已复制远端路径")
		st.CloseSheet()
	})
}
