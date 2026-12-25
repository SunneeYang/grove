package views

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mobileui "github.com/egoist/mygo/ui/mobile"
)

func renderAllOverlays(read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	// 0. Desktop Col 1 Workspace Drawer (left-anchored ui.Overlay, mounted outside read() Dynamic)
	ui.Dynamic(func() {
		p := st.Palette()
		if !st.DrawerOpen.Get() {
			return
		}
		renderWorkspaceDrawer(p, read, act, st, hooks)
	})

	// 1. Stacked bottom sheets (Hosts, Settings, Commit, Sync, FileMenu, Discard, Stash, Pair, etc.)
	// Subscribes ONLY to sheet kind/open/gen/theme/invitation-exclusion — NEVER to read() or text inputs!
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
	hasParent := len(st.SheetStack) > 1
	safeArea := ui.Current().SafeArea()
	ui.Overlay(func() {
		// Dimmed backdrop (pops top sheet on click, Escape, or Android KeyBack).
		ui.Box().Modal().
			OverlayShortcut(0, ui.KeyEscape, st.PopSheet).
			OverlayShortcut(0, ui.KeyBack, st.PopSheet).
			OnClick(st.PopSheet).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.PaddingTop(func() float32 { return safeArea.Get().Top + 12 }),
				s.PaddingBottom(func() float32 { return safeArea.Get().Bottom }),
				s.Background(p.Backdrop), s.Align(s.Center), s.Justify(s.End),
			).
			Children(func() {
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
						ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							if hasParent {
								iconBtn(p, icBackChevron, 18, p.TextSecondary, "Back to previous panel", false, st.PopSheet)
							}
							ui.Text(title).Style(
								s.Grow(1), s.MinWidth(0), s.FontSize(17), s.FontWeight(s.Bold),
								s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
							)
							iconBtn(p, icClose, 18, p.TextSecondary, "Close", false, st.CloseAllSheets)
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
	case SheetHosts:
		return "Manage Hosts"
	case SheetSettings:
		return "Settings"
	case SheetHostDetail:
		if h := HostByID(state.Hosts, st.SheetHostID); h != nil {
			return HostDisplayName(h)
		}
		return "Host Details"
	case SheetCreateBranch:
		return "New Branch"
	case SheetCreateBranchAt:
		return "New Branch from Commit"
	case SheetCreateWorktree:
		return "New Worktree"
	case SheetCommit:
		return "Commit Changes"
	case SheetSync:
		return "Sync Repository"
	case SheetFileMenu:
		return "File actions"
	case SheetDiscardConfirm:
		return "Discard changes?"
	case SheetDiscardHunkConfirm:
		return "Discard this hunk?"
	case SheetAbortConfirm:
		return "Abort Git operation?"
	case SheetSkipConfirm:
		return "Skip current commit?"
	case SheetResolveConfirm:
		return "Confirm Conflict Resolution"
	case SheetPushConfirm:
		return "Confirm Push"
	case SheetPullConfirm:
		switch st.SheetPullStrategy {
		case model.PullRebase:
			return "Confirm Pull with Rebase"
		case model.PullMerge:
			return "Confirm Pull with Merge"
		default:
			return "Confirm Fast-Forward Pull"
		}
	case SheetRemoveWorktreeConfirm:
		return "Remove worktree?"
	case SheetDeleteBranchConfirm:
		return "Delete branch?"
	case SheetRemoveHostConfirm:
		return "Remove paired host?"
	case SheetStashAndSwitchConfirm:
		return "Stash and switch branches?"
	case SheetSaveStash:
		return "Stash Changes"
	case SheetDropStashConfirm:
		return "Drop stash?"
	case SheetCommitOpConfirm:
		switch st.SheetCommitOp {
		case "checkout":
			if len(st.SheetCommitBranches) > 0 {
				return "Check out branch?"
			}
			return "Check out commit?"
		case "cherry-pick":
			return "Cherry-pick commit?"
		case "revert":
			return "Revert commit?"
		default:
			return "Confirm Commit Action"
		}
	case SheetPair:
		return "Pair a Computer"
	case SheetTableOptions:
		return "Table Diff Options"
	case SheetRepoActions:
		return "Repository Actions"
	case SheetUpdate:
		return "App Updates"
	case SheetErrorRecovery:
		if state.ErrorDiagnosis != nil {
			switch state.ErrorDiagnosis.Kind {
			case app.GitErrorPushRemoteAhead:
				return "Push rejected"
			case app.GitErrorPushProtectedBranch:
				return "Protected branch"
			case app.GitErrorHookFailed:
				return "Git hook failed"
			case app.GitErrorAuthFailed:
				return "Authentication failed"
			case app.GitErrorIdentityMissing:
				return "Git identity required"
			case app.GitErrorDirtyWorkingTree:
				return "Local changes in the way"
			case app.GitErrorMergeConflict, app.GitErrorOperationInProgress:
				return "Resolve conflicts"
			}
		}
		return "Recovery Options"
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
				hostColorDot(p, h.Meta.ID, 8)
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
		ui.Text("The remote worktree changed. Grove will check the original state before applying this action.").Style(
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
	case SheetCreateBranchAt:
		renderCreateBranchAtSheet(p, read, act, st)
		return
	case SheetCreateWorktree:
		renderCreateWorktreeSheet(p, read, act, st)
		return
	case SheetSaveStash:
		renderSaveStashSheet(p, read, act, st)
		return
	case SheetPair:
		renderPairSheet(p, read, act, st, hooks)
		return
	}

	// Non-input sheets react smoothly to live snapshots inside one sheet-scoped Dynamic.
	ui.Dynamic(func() {
		state := read()
		switch kind {
		case SheetHosts:
			renderHostsSheetContent(p, st, state, act, hooks)
		case SheetSettings:
			renderSettingsSheetContent(p, st, hooks)
		case SheetHostDetail:
			renderHostDetailSheet(p, st, state, act)
		case SheetSync:
			renderSyncSheet(p, st, state, act)
		case SheetFileMenu:
			renderFileMenuSheet(p, st, state, act)
		case SheetDiscardConfirm:
			renderDiscardConfirmSheet(p, read, st, state, act, hooks)
		case SheetDiscardHunkConfirm:
			renderDiscardHunkConfirmSheet(p, read, st, state, act, hooks)
		case SheetAbortConfirm:
			renderAbortConfirmSheet(p, st, state, act)
		case SheetSkipConfirm:
			renderSkipConfirmSheet(p, st, state, act)
		case SheetResolveConfirm:
			renderResolveConfirmSheet(p, st, state, act)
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
		case SheetStashAndSwitchConfirm:
			renderStashAndSwitchConfirmSheet(p, st, state, act)
		case SheetDropStashConfirm:
			renderDropStashConfirmSheet(p, st, state, act)
		case SheetCommitOpConfirm:
			renderCommitOpConfirmSheet(p, st, state, act)
		case SheetTableOptions:
			renderTableOptionsSheet(p, st, state, act)
		case SheetRepoActions:
			renderRepoActionsSheet(p, st, state, act)
		case SheetUpdate:
			renderUpdateSheet(p, st, hooks)
		case SheetErrorRecovery:
			renderErrorRecoverySheet(p, st, state, act, hooks)
		}
	})
}

func renderHostDetailSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	h := HostByID(state.Hosts, st.SheetHostID)
	if h == nil {
		ui.Text("This host no longer exists.").Style(s.FontSize(13), s.TextColor(p.TextMuted))
		return
	}
	addr := h.Meta.Address
	if addr == "" {
		addr = h.Config.Address
	}
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		hostColorDot(p, h.Meta.ID, 9)
		statusDot(p, h.Status)
		ui.Text(HostStatusLabel(h)).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))
	})
	if h.Meta.RelayParentID != "" {
		parent := h.Meta.RelayParentName
		if parent == "" {
			parent = h.Meta.RelayParentID
		}
		ui.Text(fmt.Sprintf("Relayed via %s. Keep that computer online and connected to SSH.", parent)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
	} else if addr != "" {
		ui.Text(addr).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextMuted))
	}
	if h.LastError != "" {
		ui.Text("Error: "+h.LastError).Style(s.FontSize(12), s.TextColor(p.Removed))
	}
	sheetItemRow(p, icTabRepos, "View in Workspace", fmt.Sprintf("Repositories: %d", len(h.Repos)), false, false, false, nil, func() {
		st.HostScope.Set(h.Meta.ID)
		st.CloseAllSheets()
		st.DrawerOpen.Set(true)
	})
	sheetItemRow(p, icRefresh, "Reconnect", "", false, false, false, nil, func() {
		if act.Reconnect != nil {
			act.Reconnect(h.Meta.ID)
		}
		st.CloseAllSheets()
	})
	sheetItemRow(p, icSync, "Scan Repositories", "", false, false, false, nil, func() {
		if act.Refresh != nil {
			act.Refresh(h.Meta.ID)
		}
		st.CloseAllSheets()
	})
	if h.Meta.RelayParentID == "" {
		sheetItemRow(p, icTrash, "Remove Computer…", "Delete the pairing credentials on this device", false, true, false, nil, func() {
			st.PushSheet(SheetRemoveHostConfirm, st.CapturedTarget)
		})
	}
}

func renderCreateBranchSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	ui.Dynamic(func() {
		targetContextCard(p, read(), target)
	})
	ui.TextInput(st.BranchNameInput).Placeholder("Branch name, e.g. feat/mobile-fix").Label("New branch name").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Dynamic(func() {
		state := read()
		name := strings.TrimSpace(st.BranchNameInput.Get())
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || name == ""
		primaryBtn(p, "Create Branch", disabled, func() {
			if act.CreateBranch != nil {
				act.CreateBranch(target, name)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
	})
}

func renderCreateBranchAtSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	commitSHA := st.SheetCommitSHA
	ui.Dynamic(func() {
		targetContextCard(p, read(), target)
	})
	ui.Text("Start from commit: "+ShortSHA(commitSHA)).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextSecondary))
	ui.TextInput(st.BranchNameInput).Placeholder("Branch name, e.g. hotfix/from-commit").Label("New branch name").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Dynamic(func() {
		state := read()
		name := strings.TrimSpace(st.BranchNameInput.Get())
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || name == "" || commitSHA == ""
		primaryBtn(p, "Create Branch Here", disabled, func() {
			if act.CreateBranchAt != nil {
				act.CreateBranchAt(target, name, commitSHA)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
	})
}

func renderCreateWorktreeSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	ui.Watch(st.WTNewBranch.Get, func(on, prev bool) {
		if on && !prev {
			st.ClearWTBranchRef()
		}
	})
	ui.Dynamic(func() {
		state := read()
		targetContextCard(p, state, target)
		// Quick branch picker chips from available local branches not checked out in any active worktree.
		type pickableBranch struct {
			localName string
			fullRef   string
		}
		var pickable []pickableBranch
		for _, b := range state.Branches {
			if b.IsRemote || b.IsCurrent {
				continue
			}
			localName := branchCheckoutLocalName(b)
			if localName == "" {
				continue
			}
			if app.FindBranchWorktree(state.Repo.Worktrees, localName, "") != "" {
				continue
			}
			pickable = append(pickable, pickableBranch{
				localName: localName,
				fullRef:   branchSwitchRef(b),
			})
		}
		if len(pickable) > 0 {
			ui.Text("Choose an existing branch").Style(s.FontSize(12), s.TextColor(p.TextMuted))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				for _, item := range pickable {
					b := item
					selected := !st.WTNewBranch.Get() && st.WTBranchInput.Get() == b.localName &&
						(st.WTBranchRef.Get() == b.fullRef || (st.WTBranchRef.Get() == "" && b.fullRef == ""))
					controlChip(p, b.localName, selected, func() {
						st.WTBranchInput.Set(b.localName)
						st.WTBranchRef.Set(b.fullRef)
						st.wtBranchRefLabel = b.localName
						st.WTNewBranch.Set(false)
					})
				}
			})
		}
	})
	ui.TextInput(st.WTBranchInput).Placeholder("Branch name, e.g. feat/sidebar").OnChange(func() {
		st.ClearWTBranchRef()
	}).Label("Worktree branch name").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.TextInput(st.WTPathInput).Placeholder("Remote path (leave blank for default)").Label("Remote worktree path").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text("Create a new branch (-b)").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
		mobileui.Switch(st.WTNewBranch, "Create a new branch")
	})
	ui.Dynamic(func() {
		state := read()
		br := strings.TrimSpace(st.WTBranchInput.Get())
		wtPath := strings.TrimSpace(st.WTPathInput.Get())
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || br == ""
		primaryBtn(p, "Create Worktree", disabled, func() {
			if act.CreateWorktree != nil {
				newBranch := st.WTNewBranch.Peek()
				branchArg := br
				if !newBranch {
					if ref := st.WTBranchRef.Peek(); ref != "" && br == st.wtBranchRefLabel {
						branchArg = ref
					}
				}
				act.CreateWorktree(target, branchArg, wtPath, newBranch)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
	})
}

func renderSaveStashSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState) {
	target := st.CapturedTarget
	ui.Dynamic(func() {
		targetContextCard(p, read(), target)
	})
	ui.TextInput(st.StashMessageInput).Placeholder("Stash message (optional)").Label("Stash message").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text("Include untracked files (-u)").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
		mobileui.Switch(st.StashIncludeUntracked, "Include untracked files")
	})
	ui.Dynamic(func() {
		state := read()
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || len(state.Changes) == 0
		primaryBtn(p, "Save Stash", disabled, func() {
			if act.SaveStash != nil {
				act.SaveStash(target, strings.TrimSpace(st.StashMessageInput.Peek()), st.StashIncludeUntracked.Peek())
			}
			st.StashMessageInput.Set("")
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
	})
}

func renderCommitSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	// Capture target at sheet open; require explicit user refresh when Target changes (e.g. after hook failure).
	captured := ui.NewSignal(st.CapturedTarget)

	// Auto-prefill verified HEAD commit message & explicitly clear CommitPush when toggling Amend ON.
	ui.Watch(st.CommitAmend.Get, func(on, prev bool) {
		if on && !prev {
			if st.CommitPush.Peek() {
				st.CommitPush.Set(false)
			}
			cur := ui.Untrack(read)
			if cur.CanAmend {
				prefillHeadMessageIfBlank(st, cur, captured.Peek().Key)
			}
		}
	})

	// 1. Dynamic context, visible backend error banner, stale-target notice, and staged file summary
	ui.Dynamic(func() {
		state := read()
		capTarget := captured.Get()
		targetContextCard(p, state, capTarget)

		if state.Error != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8),
				s.Align(s.Center), s.Background(p.DangerBg),
			).Children(func() {
				icWarn.at(14, p.Danger)
				ui.Text(state.Error).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5), s.TextColor(p.Danger))
			})
		}

		if capTarget != state.Target {
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Background(p.BannerWarnBg),
			).Children(func() {
				ui.Text("The repository changed. Review it again before committing.").Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText))
				secondaryBtn(p, "Refresh and Review", state.Loading || state.Busy != "" || state.Target.Key.Path == "", func() {
					hooks.selection()
					st.CapturedTarget = state.Target
					captured.Set(state.Target)
				}).Style(s.Width(s.Fill))
			})
		}

		var stagedNames []string
		for _, c := range state.Changes {
			if c.Staged == nil {
				continue
			}
			base, _ := FileBaseAndDir(c.Path)
			if c.Unstaged != nil {
				base += " (partial)"
			}
			stagedNames = append(stagedNames, base)
		}
		unstagedHunks, hunksKnown := CountUnstagedHunks(state.Changes)
		unstagedFiles := CountUnstagedFiles(state.Changes)

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(fmt.Sprintf("Staged files · %d", len(stagedNames))).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			if hunksKnown && unstagedHunks > 0 {
				ui.Text(fmt.Sprintf("Hunks excluded: %d", unstagedHunks)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			} else if unstagedFiles > 0 {
				ui.Text(fmt.Sprintf("Unstaged files: %d", unstagedFiles)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}
		})
		if len(stagedNames) > 0 {
			ui.Text(strings.Join(stagedNames, ", ")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
		}
	})

	// 2. Stable per-worktree commit message TextArea: mounted ONCE and NEVER rebuilt on keystroke or snapshot!
	ui.TextArea(st.DraftText).Placeholder("Enter a commit message…").OnChange(func() {
		st.SaveDraft(captured.Peek().Key, st.DraftText.Peek())
	}).Label("Commit message").Style(
		s.Width(s.Fill), s.MinHeight(86), s.Padding(10, 12), s.Radius(8),
		s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary),
	)

	// 3. Dynamic character counter, switches, target summary, and submit button
	ui.Dynamic(func() {
		state := read()
		capTarget := captured.Get()
		targetStale := capTarget != state.Target
		h := HostByID(state.Hosts, capTarget.Key.HostID)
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
				ui.Text("Use 50 characters or fewer for the subject").Style(s.FontSize(12), s.TextColor(p.Modified))
			} else {
				ui.Text("Subject length").Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}
			ui.Text(fmt.Sprintf("%d / 50", firstLen)).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
		})

		// Amend switch (strictly gated by state.CanAmend; visually disabled while Loading/Busy)
		transientBusy := state.Busy != "" || state.Loading
		amendDisabled := transientBusy || !state.CanAmend
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(46), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.BorderWidth(1, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text("Amend Last Commit").Style(s.FontSize(14), s.TextColor(func() s.Color {
				if amendDisabled {
					return p.TextMuted
				}
				return p.TextPrimary
			}))
			ui.Box().Disabled(amendDisabled).Style(s.Disabled(s.Opacity(0.4))).Children(func() {
				mobileui.Switch(st.CommitAmend, "Amend Last Commit")
			})
		})
		if !transientBusy && !state.CanAmend {
			ui.Text(amendDisabledReason(state)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
		}

		amend := st.CommitAmend.Get() && (state.CanAmend || transientBusy)
		if amend && state.HeadMessageError != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8),
				s.Align(s.Center), s.Background(p.BannerWarnBg),
			).Children(func() {
				icWarn.at(14, p.Modified)
				ui.Text(state.HeadMessageError).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.BannerWarnText))
				smallActionBtn(p, "Retry", "Retry loading the last commit message", p.Accent, p.AccentSubtle, transientBusy || act.RefreshHeadMessage == nil, func() {
					act.RefreshHeadMessage(state.Target)
				})
			})
		}

		// Push opt-in (default OFF; explicitly cleared when Amend turns ON; disabled when behind, amend, or !CanPush)
		pushDisabled := transientBusy || !state.CanPush || state.Repo.Behind > 0 || amend
		pushOn := st.CommitPush.Get() && !pushDisabled
		upstream := state.Upstream
		isNewBranch := upstream == ""
		if upstream == "" {
			upstream = "origin/" + capTarget.Branch
		}
		pushLabel := "Push after committing"
		if isNewBranch && state.CanPush {
			pushLabel = "Publish branch and push (-u)"
		}

		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(46), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text(pushLabel).Style(s.FontSize(14), s.TextColor(func() s.Color {
				if pushDisabled {
					return p.TextMuted
				}
				return p.TextPrimary
			}))
			ui.Box().Disabled(pushDisabled).Style(s.Disabled(s.Opacity(0.4))).Children(func() {
				mobileui.Switch(st.CommitPush, "Push after committing")
			})
		})

		var summary string
		switch {
		case pushOn && isNewBranch:
			summary = fmt.Sprintf("Publish the full branch history to %s and set the upstream (git push -u).", upstream)
		case pushOn:
			totalPush := state.Repo.Ahead + 1
			if state.Repo.Ahead > 0 {
				summary = fmt.Sprintf("Push to %s · %d commits in total, including %d already waiting to be pushed.", upstream, totalPush, state.Repo.Ahead)
			} else {
				summary = fmt.Sprintf("Push one commit to %s.", upstream)
			}
		case state.Repo.Behind > 0:
			summary = fmt.Sprintf("Behind by %d. Commit locally and pull before pushing.", state.Repo.Behind)
		case amend:
			summary = fmt.Sprintf("Amend the last commit on %s. You can change just the message. Push separately.", hostName)
		case !state.CanPush && state.PushDisabledReason != "":
			summary = fmt.Sprintf("Commit to %s only. %s", hostName, state.PushDisabledReason)
		case !state.CanPush:
			summary = fmt.Sprintf("Commit to %s only. Push is unavailable.", hostName)
		default:
			summary = fmt.Sprintf("Commit to %s without pushing to %s.", hostName, upstream)
		}
		ui.Text(summary).Style(s.FontSize(12.5), s.TextColor(p.TextSecondary))

		trimmed := strings.TrimSpace(draft)
		canSubmit := !targetStale && state.CanWrite && state.Busy == "" && state.File.Commit == "" &&
			trimmed != "" && (stagedCount > 0 || amend) && (!pushOn || (state.CanPush && state.Repo.Behind == 0))
		btnText := commitSubmitLabel(hostName, capTarget.Branch, amend, pushOn, isNewBranch, state.Repo.Ahead)
		primaryBtn(p, btnText, !canSubmit, func() {
			hooks.light()
			msg := strings.TrimSpace(st.DraftText.Peek())
			if msg == "" {
				return
			}
			submitTarget := captured.Peek()
			st.RecordSubmittedCommit(submitTarget, msg)
			if act.Commit != nil {
				act.Commit(submitTarget, msg, amend, pushOn)
			}
		}).Style(s.Width(s.Fill))
	})
}

func renderSyncSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	upstream := state.Upstream
	isNewBranch := upstream == ""
	if upstream == "" {
		upstream = "origin/" + target.Branch
	}
	if isNewBranch {
		ui.Text(fmt.Sprintf("New branch (not tracking %s)", upstream)).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
	} else {
		ui.Text(fmt.Sprintf("%s · %d ahead, %d behind", upstream, state.Repo.Ahead, state.Repo.Behind)).Style(
			s.FontSize(13), s.TextColor(p.TextSecondary),
		)
	}

	writeOff := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key
	cleanTree := len(state.Changes) == 0
	pullFFDisabled := writeOff || isNewBranch || state.Repo.Behind == 0 || !cleanTree || state.Repo.Ahead > 0
	pullStrategyDisabled := writeOff || isNewBranch || !cleanTree
	canPublish := isNewBranch && state.CanPush && !writeOff
	hasRemote := slices.ContainsFunc(state.Branches, func(b model.BranchInfo) bool { return b.IsRemote })
	canPushAny := !writeOff && !state.Operation.InProgress && !state.Operation.HasConflicts &&
		(state.CanPush || (hasRemote && len(app.LocalPushBranches(state.Branches)) > 0))
	pushDisabled := !canPushAny

	sheetItemRow(p, icFetch, "Fetch", "Update remote refs without changing files", false, false, writeOff, nil, func() {
		if act.Fetch != nil {
			act.Fetch(target)
		}
		st.CloseAllSheets()
	})

	pullFFSub := "Fast-forward without creating a merge"
	if isNewBranch {
		pullFFSub = "No upstream set"
	} else if !cleanTree {
		pullFFSub = "Commit or stash your changes first"
	} else if state.Repo.Ahead > 0 && state.Repo.Behind > 0 {
		pullFFSub = "Branches diverged. Pull with rebase or merge."
	} else if state.Repo.Behind == 0 {
		pullFFSub = "Already up to date"
	}
	sheetItemRow(p, icPull, fmt.Sprintf("Pull Fast-Forward Only (↓%d)", state.Repo.Behind), pullFFSub, false, false, pullFFDisabled, nil, func() {
		st.SheetPullStrategy = model.PullFFOnly
		st.PushSheet(SheetPullConfirm, target)
	})

	pullStratSub := "Pull upstream changes into a clean worktree"
	if isNewBranch {
		pullStratSub = "No upstream set"
	} else if !cleanTree {
		pullStratSub = "Commit or stash your changes first"
	}
	sheetItemRow(p, icPull, "Pull with Rebase", pullStratSub, false, false, pullStrategyDisabled, nil, func() {
		st.SheetPullStrategy = model.PullRebase
		st.PushSheet(SheetPullConfirm, target)
	})
	sheetItemRow(p, icPull, "Pull with Merge", pullStratSub, false, false, pullStrategyDisabled, nil, func() {
		st.SheetPullStrategy = model.PullMerge
		st.PushSheet(SheetPullConfirm, target)
	})

	pushTitle := fmt.Sprintf("Push (↑%d)", state.Repo.Ahead)
	pushSub := fmt.Sprintf("Push to %s", upstream)
	if canPublish {
		pushTitle = "Publish Branch (-u)"
		pushSub = fmt.Sprintf("Push and set %s as the upstream", upstream)
	} else if !state.CanPush && state.PushDisabledReason != "" {
		pushSub = state.PushDisabledReason
	} else if state.Repo.Behind > 0 {
		pushSub = "Pull before pushing. This branch is behind."
	} else if !state.CanPush {
		pushSub = "Offline or no upstream"
	} else if state.Repo.Ahead == 0 {
		pushSub = "No commits to push"
	}
	sheetItemRow(p, icPush, pushTitle, pushSub, canPublish, false, pushDisabled, nil, func() {
		st.PreparePushSheet(state, "")
		st.PushSheet(SheetPushConfirm, target)
	})
	sheetItemRow(p, icBranch, "Branches, Stashes and Worktrees", "Manage in the Branches tab", false, false, false, nil, func() {
		st.Tab.Set(TabRefs)
		st.FocusDiff.Set(false)
		st.CloseAllSheets()
	})
	if h := HostByID(state.Hosts, target.Key.HostID); h != nil {
		sheetItemRow(p, icTabHosts, "Host Connection", HostDisplayName(h)+" · "+HostStatusLabel(h), false, false, false, nil, func() {
			st.SheetHostID = h.Meta.ID
			st.PushSheet(SheetHostDetail, target)
		})
	}
}

func renderPushConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)
	hostName := HostDisplayName(HostByID(state.Hosts, target.Key.HostID))
	allBranches := mobilePushBranches(state)
	locals := app.LocalPushBranches(allBranches)

	// Initialize default selection if opened directly without PreparePushSheet.
	if st.PushBranch.Peek() == "" && !state.Repo.Detached {
		if br, ok := app.DefaultPushBranch(allBranches, state.Target.Branch); ok {
			st.PushBranch.Set(app.PushLocalBranchName(br))
			if targets := app.PushTargetsForBranch(br, allBranches, "origin"); len(targets) > 0 {
				st.PushTargetKey.Set(targets[0].Key())
			}
		}
	}

	expandedPicker := ui.NewSignal("")

	ui.Dynamic(func() {
		selBranchName := st.PushBranch.Get()
		selTargetKey := st.PushTargetKey.Get()
		pushTags := st.PushAllTags.Get()
		forcePush := st.PushForce.Get()
		openPicker := expandedPicker.Get()

		br, hasBranch := app.DefaultPushBranch(allBranches, selBranchName)
		if selBranchName == "" {
			hasBranch = false
		}
		targets := app.PushTargetsForBranch(br, allBranches, "origin")
		var chosen app.PushTarget
		hasTarget := false
		if hasBranch && len(targets) > 0 {
			chosen = targets[0]
			hasTarget = true
			for _, t := range targets {
				if t.Key() == selTargetKey {
					chosen = t
					break
				}
			}
		}

		// Unified recessed Push Route card (Branch -> To) with expandable 44dp touch pickers.
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(4), s.Radius(10),
			s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		).Children(func() {
			// Branch row
			branchIconCol := p.Accent
			if len(locals) == 0 {
				branchIconCol = p.TextMuted
			}
			ui.ButtonBase().Label("Push branch").Disabled(len(locals) == 0).OnClick(func() {
				if openPicker == "branch" {
					expandedPicker.Set("")
				} else {
					expandedPicker.Set("branch")
				}
			}).Style(
				s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 10), s.Gap(8),
				s.Align(s.Center), s.Radius(6), s.Background(s.Transparent),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				s.Disabled(s.Opacity(0.5)),
			).Children(func() {
				ui.Text("Branch").Style(s.Width(48), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					icBranch.at(15, branchIconCol)
				})
				branchText, branchFg := selBranchName, p.TextPrimary
				if branchText == "" {
					branchText, branchFg = "Select a local branch…", p.TextMuted
				}
				ui.Text(branchText).Style(
					s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(13.5),
					s.TextColor(branchFg), s.SingleLine(true), s.Ellipsis("…"),
				)
				if hasBranch && br.Ahead > 0 {
					pillBadge(p, fmt.Sprintf("↑%d", br.Ahead), p.Ahead, p.Ahead.Alpha(0.14))
				}
				if hasBranch && br.Behind > 0 {
					pillBadge(p, fmt.Sprintf("↓%d", br.Behind), p.Behind, p.BehindBg)
				}
				if openPicker == "branch" {
					icUpChevron.at(14, p.TextMuted)
				} else {
					icUpDown.at(14, p.TextMuted)
				}
			})

			if openPicker == "branch" && len(locals) > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() { hairlineH(p) })
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(2)).Children(func() {
					for _, item := range locals {
						b := item
						name := app.PushLocalBranchName(b)
						active := hasBranch && app.PushLocalBranchName(br) == name
						rowBg := s.Transparent
						if active {
							rowBg = p.BgSelected
						}
						ui.ButtonBase().Label(name).OnClick(func() {
							st.PushBranch.Set(name)
							if next := app.PushTargetsForBranch(b, allBranches, "origin"); len(next) > 0 {
								st.PushTargetKey.Set(next[0].Key())
							} else {
								st.PushTargetKey.Set("")
							}
							expandedPicker.Set("")
						}).Style(
							s.Width(s.Fill), s.MinHeight(44), s.Padding(6, 10), s.Gap(8),
							s.Align(s.Center), s.Radius(6), s.Background(rowBg),
							s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
						).Children(func() {
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								if active {
									icCheck.at(14, p.Accent)
								}
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(name).Style(s.Font(theme.FontMono), s.FontSize(13), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
								subParts := make([]string, 0, 3)
								if b.IsCurrent {
									subParts = append(subParts, "current worktree")
								}
								if b.Upstream != "" {
									subParts = append(subParts, b.Upstream)
								}
								if len(subParts) > 0 {
									ui.Text(strings.Join(subParts, ", ")).Style(s.FontSize(11.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
								}
							})
							if b.Ahead > 0 {
								pillBadge(p, fmt.Sprintf("↑%d", b.Ahead), p.Ahead, p.Ahead.Alpha(0.14))
							}
							if b.Behind > 0 {
								pillBadge(p, fmt.Sprintf("↓%d", b.Behind), p.Behind, p.BehindBg)
							}
						})
					}
				})
			}

			ui.Box().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() { hairlineH(p) })

			// Destination row
			destDisabled := !hasBranch || len(targets) == 0
			destIconCol := p.TextSecondary
			if destDisabled {
				destIconCol = p.TextMuted
			}
			ui.ButtonBase().Label("Push destination").Disabled(destDisabled).OnClick(func() {
				if openPicker == "target" {
					expandedPicker.Set("")
				} else {
					expandedPicker.Set("target")
				}
			}).Style(
				s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 10), s.Gap(8),
				s.Align(s.Center), s.Radius(6), s.Background(s.Transparent),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				s.Disabled(s.Opacity(0.5)),
			).Children(func() {
				ui.Text("To").Style(s.Width(48), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					icRemoteGlobe.at(15, destIconCol)
				})
				if !hasTarget {
					ui.Text("Select destination…").Style(
						s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(13.5),
						s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
					)
				} else if chosen.Remote != "" && chosen.RemoteBranch != "" {
					ui.Spans([]ui.Span{
						{Text: chosen.Remote + "/", Style: s.TextColor(p.TextSecondary)},
						{Text: chosen.RemoteBranch, Style: s.TextColor(p.TextPrimary)},
					}).Style(
						s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(13.5),
						s.SingleLine(true), s.Ellipsis("…"),
					)
				} else {
					ui.Text(chosen.DisplayRef()).Style(
						s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(13.5),
						s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
					)
				}
				if hasTarget {
					switch {
					case chosen.CreatesNew && chosen.SetUpstream:
						pillBadge(p, "new (-u)", p.Accent, p.AccentSubtle)
					case chosen.CreatesNew:
						pillBadge(p, "new", p.Accent, p.AccentSubtle)
					case chosen.IsDefault:
						ui.Text("default").Style(s.FontSize(11.5), s.TextColor(p.TextMuted), s.NoShrink(true))
					}
				}
				if openPicker == "target" {
					icUpChevron.at(14, p.TextMuted)
				} else {
					icUpDown.at(14, p.TextMuted)
				}
			})

			if openPicker == "target" && len(targets) > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() { hairlineH(p) })
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(2)).Children(func() {
					for _, item := range targets {
						t := item
						active := hasTarget && chosen.Key() == t.Key()
						rowBg := s.Transparent
						if active {
							rowBg = p.BgSelected
						}
						sub := "existing remote branch"
						switch {
						case t.IsDefault && t.CreatesNew && t.SetUpstream:
							sub = "default, creates remote branch and sets upstream (-u)"
						case t.IsDefault && !t.CreatesNew:
							sub = "default tracked upstream"
						case t.CreatesNew:
							sub = "creates remote branch"
						}
						ui.ButtonBase().Label(t.DisplayRef()).OnClick(func() {
							st.PushTargetKey.Set(t.Key())
							expandedPicker.Set("")
						}).Style(
							s.Width(s.Fill), s.MinHeight(44), s.Padding(6, 10), s.Gap(8),
							s.Align(s.Center), s.Radius(6), s.Background(rowBg),
							s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
						).Children(func() {
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								if active {
									icCheck.at(14, p.Accent)
								}
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Spans([]ui.Span{
									{Text: t.Remote + "/", Style: s.TextColor(p.TextSecondary)},
									{Text: t.RemoteBranch, Style: s.TextColor(p.TextPrimary)},
								}).Style(s.Font(theme.FontMono), s.FontSize(13), s.SingleLine(true), s.Ellipsis("…"))
								ui.Text(sub).Style(s.FontSize(11.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
							})
						})
					}
				})
			}
		})

		// Contextual warnings in calm rounded callouts.
		switch {
		case len(locals) == 0:
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Radius(8),
				s.Background(p.BannerWarnBg), s.BorderWidth(1), s.BorderColor(p.BannerWarnBorder),
			).Children(func() {
				icWarn.at(14, p.HealthWarn)
				ui.Text("No local branches available to push.").Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText))
			})
		case !hasBranch:
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Radius(8),
				s.Background(p.BannerWarnBg), s.BorderWidth(1), s.BorderColor(p.BannerWarnBorder),
			).Children(func() {
				icWarn.at(14, p.HealthWarn)
				ui.Text("HEAD is detached in this worktree — choose a local branch above to push.").Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText))
			})
		case hasTarget && br.Behind > 0 && chosen.IsDefault && !forcePush:
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Radius(8),
				s.Background(p.BannerWarnBg), s.BorderWidth(1), s.BorderColor(p.BannerWarnBorder),
			).Children(func() {
				icWarn.at(14, p.HealthWarn)
				ui.Text(fmt.Sprintf("'%s' is %d commit(s) behind %s — pull first, or enable Force push.", br.Name, br.Behind, chosen.DisplayRef())).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText))
			})
		case hasTarget && !chosen.IsDefault && chosen.RemoteBranch != app.PushLocalBranchName(br):
			ui.Text(fmt.Sprintf("Pushes '%s' to '%s' without changing upstream tracking.", br.Name, chosen.DisplayRef())).
				Style(s.FontSize(12), s.TextColor(p.TextMuted))
		}

		// Aligned flush options with quiet mono flag hints; danger tint appears only when armed.
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(48), s.Padding(4, 2), s.Gap(10),
				s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text("Push all tags").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
					ui.Text("--tags").Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextMuted))
				})
				mobileui.Switch(st.PushAllTags, "Push all tags")
			})

			flagCol := p.TextMuted
			if forcePush {
				flagCol = p.Danger
			}
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(48), s.Padding(4, 2), s.Gap(10),
				s.Align(s.Center), s.Justify(s.SpaceBetween),
			).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text("Force push").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
					ui.Text("--force-with-lease").Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(flagCol))
				})
				mobileui.Switch(st.PushForce, "Force push")
			})
		})

		if forcePush {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Radius(8),
				s.Background(p.DangerBg), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.28)),
			).Children(func() {
				icWarn.at(14, p.Danger)
				ui.Text("Rewrites remote history only if it matches your last fetch.").Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.Danger),
				)
			})
		}

		hasRemoteRef := state.CanPush || (hasTarget && slices.ContainsFunc(allBranches, func(ref model.BranchInfo) bool {
			return ref.IsRemote && strings.HasPrefix(ref.FullRef, "refs/remotes/"+chosen.Remote+"/")
		}))
		behindBlocked := hasBranch && hasTarget && !forcePush && chosen.IsDefault && (br.Behind > 0 || (br.IsCurrent && state.Repo.Behind > 0))
		disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key ||
			state.Operation.InProgress || state.Operation.HasConflicts || !hasBranch || !hasTarget || !hasRemoteRef || behindBlocked

		btnLabel := "Push · " + hostName
		if hasTarget {
			if forcePush {
				btnLabel = fmt.Sprintf("Force Push · %s · %s", hostName, chosen.DisplayRef())
			} else if chosen.SetUpstream && chosen.CreatesNew {
				btnLabel = fmt.Sprintf("Publish · %s · %s (-u)", hostName, chosen.DisplayRef())
			} else if br.Ahead > 0 && chosen.IsDefault {
				btnLabel = fmt.Sprintf("Push · %s · %s (↑%d)", hostName, chosen.DisplayRef(), br.Ahead)
			} else {
				btnLabel = fmt.Sprintf("Push · %s · %s", hostName, chosen.DisplayRef())
			}
		}

		onSubmit := func() {
			if !hasBranch || !hasTarget {
				return
			}
			opts := app.BuildPushOptions(br, chosen, pushTags, forcePush)
			if act.PushWithOptions != nil {
				act.PushWithOptions(target, opts)
			} else if act.Push != nil {
				act.Push(target)
			}
			st.CloseAllSheets()
		}
		if forcePush {
			dangerBtn(p, btnLabel, disabled, onSubmit).Style(s.Width(s.Fill))
		} else {
			primaryBtn(p, btnLabel, disabled, onSubmit).Style(s.Width(s.Fill))
		}
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
	})
}

func renderPullConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	strategy := st.SheetPullStrategy
	if strategy == "" {
		strategy = model.PullFFOnly
	}
	targetContextCard(p, state, target)
	hostName := HostDisplayName(HostByID(state.Hosts, target.Key.HostID))
	upstream := state.Upstream
	if upstream == "" {
		upstream = "origin/" + target.Branch
	}
	desc := fmt.Sprintf("Pull from %s (↓%d) and fast-forward the worktree on %s?", upstream, state.Repo.Behind, hostName)
	switch strategy {
	case model.PullRebase:
		desc = fmt.Sprintf("Pull from %s and replay your local commits on top of the upstream changes?", upstream)
	case model.PullMerge:
		desc = fmt.Sprintf("Pull from %s and merge the changes into the current branch?", upstream)
	}
	ui.Text(desc).Style(s.FontSize(13.5), s.TextColor(p.TextPrimary))
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != target.Key || len(state.Changes) > 0 || state.Upstream == ""
	if strategy == model.PullFFOnly {
		disabled = disabled || state.Repo.Behind == 0 || state.Repo.Ahead > 0
	}
	primaryBtn(p, "Pull · "+hostName, disabled, func() {
		if act.Pull != nil {
			act.Pull(target, strategy)
		} else if strategy == model.PullFFOnly && act.PullFF != nil {
			act.PullFF(target)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func unverifiedConflictReason(filePath string, c mobile.Change, diff *model.FileDiff) string {
	switch c.UnstagedProblem {
	case "binary":
		return "Binary conflicts must be resolved on desktop."
	case "":
		// fall through to diff / FileChange checks
	default:
		return "File cannot be verified on mobile; resolve on desktop."
	}
	if diff != nil && diff.Path == filePath {
		if diff.Image != nil || diff.Table != nil {
			return ""
		}
		if diff.IsBinary || (diff.Conflict != nil && (diff.Conflict.Ours.IsBinary || diff.Conflict.Theirs.IsBinary)) {
			return "Binary conflicts must be resolved on desktop."
		}
	}
	if c.Unstaged != nil && c.Unstaged.IsBinary {
		return "Binary conflicts must be resolved on desktop."
	}
	return ""
}

func renderFileMenuSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	target := st.CapturedTarget
	filePath := st.SheetFilePath
	targetContextCard(p, state, target)
	ui.Text(filePath).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextPrimary))

	c, _, ok := ChangeByPath(state.Changes, filePath)
	writeOff := !state.CanWrite || state.Busy != "" || state.Target != target || state.File.Commit != ""
	isConflicted := IsConflictedChange(state, filePath)

	if isConflicted {
		blockReason := unverifiedConflictReason(filePath, c, state.Diff)
		resolveOff := writeOff || act.ResolveConflict == nil || blockReason != ""
		if blockReason != "" {
			ui.Text(blockReason).Style(
				s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(p.Modified),
			)
		}
		var conflict *model.ConflictDiff
		if state.Diff != nil && state.Diff.Path == filePath {
			conflict = state.Diff.Conflict
		}
		code := mobileConflictCode(c, conflict)
		oursOID, theirsOID := "", ""
		if conflict != nil {
			oursOID, theirsOID = conflict.Ours.BlobOID, conflict.Theirs.BlobOID
		}
		pushResolveConfirm := func(res model.ConflictResolution) {
			st.SheetResolvePath = filePath
			st.SheetResolveKind = res
			st.SheetResolveCode = code
			st.SheetResolveOursOID = oursOID
			st.SheetResolveTheirsOID = theirsOID
			st.SheetResolveOpKind = state.Operation.Kind
			st.SheetResolveOpSHA = state.Operation.CurrentSHA
			st.PushSheet(SheetResolveConfirm, target)
		}

		oursMeta := mobileConflictAction(state, filePath, c, conflict, model.ConflictOurs)
		theirsMeta := mobileConflictAction(state, filePath, c, conflict, model.ConflictTheirs)
		markMeta := mobileConflictAction(state, filePath, c, conflict, model.ConflictMarkResolved)

		sheetItemRow(p, icCheck, oursMeta.title, oursMeta.subtitle, false, oursMeta.danger, resolveOff, nil, func() {
			pushResolveConfirm(model.ConflictOurs)
		})
		sheetItemRow(p, icCheck, theirsMeta.title, theirsMeta.subtitle, false, theirsMeta.danger, resolveOff, nil, func() {
			pushResolveConfirm(model.ConflictTheirs)
		})
		if conflict != nil && conflict.WorkingMarkers == 0 {
			sheetItemRow(p, icCheck, markMeta.title, markMeta.subtitle, true, false, resolveOff, nil, func() {
				if act.ResolveConflict != nil {
					act.ResolveConflict(target, filePath, model.ConflictMarkResolved)
				}
				st.CloseAllSheets()
			})
		} else {
			sheetItemRow(p, icWarn, markMeta.title, markMeta.subtitle, false, true, resolveOff, nil, func() {
				pushResolveConfirm(model.ConflictMarkResolved)
			})
		}
	} else {
		// Expose BOTH Stage remaining AND Unstage for partially staged files!
		if ok && c.Unstaged != nil {
			stageLabel := "Stage File"
			if c.Staged != nil {
				stageLabel = "Stage Remaining Changes"
			}
			sheetItemRow(p, icCheck, stageLabel, "", false, false, writeOff, nil, func() {
				if act.Stage != nil {
					act.Stage(target, filePath, false)
				}
				st.CloseAllSheets()
			})
		}
		if ok && c.Staged != nil {
			sheetItemRow(p, icMinus, "Unstage File", "", false, false, writeOff, nil, func() {
				if act.Stage != nil {
					act.Stage(target, filePath, true)
				}
				st.CloseAllSheets()
			})
		}
	}

	canDiscard, discardReason := CanDiscardChange(state, c)
	if state.Target.Key != target.Key {
		canDiscard = false
		discardReason = "You switched to another repository."
	} else if !ok {
		canDiscard = false
		discardReason = "This file is no longer in Changes."
	}
	discardTitle := "Discard Unstaged Changes…"
	if ok && IsUntrackedChange(c) {
		discardTitle = "Delete Untracked File…"
	}
	sheetItemRow(p, icTrash, discardTitle, discardReason, false, true, !canDiscard, nil, func() {
		st.SheetFilePath = filePath
		st.PushSheet(SheetDiscardConfirm, target)
	})
}

func renderDiscardConfirmSheet(p theme.Palette, read func() mobile.State, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	capturedTarget := st.CapturedTarget
	capturedPath := st.SheetFilePath

	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	c, _, ok := ChangeByPath(state.Changes, capturedPath)
	canDiscard, reason := CanDiscardChange(state, c)
	if state.Target.Key != capturedTarget.Key {
		canDiscard = false
		reason = "Repository changed. Reopen the confirmation panel."
	}

	ui.Text(capturedPath).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
	if !ok || !canDiscard {
		ui.Text("Disabled: "+reason).Style(s.FontSize(13), s.TextColor(p.Danger))
		secondaryBtn(p, "Close", false, st.PopSheet).Style(s.Width(s.Fill))
		return
	}

	impact := "Permanently discard unstaged changes to this file? This can't be undone."
	if IsUntrackedChange(c) {
		impact = "Permanently delete this untracked file? This can't be undone."
	} else if c.Staged != nil {
		impact = "Discard only unstaged changes? Staged changes will be kept. This can't be undone."
	}
	ui.Text(impact).Style(s.FontSize(13), s.TextColor(p.TextSecondary))

	bioRequired := st.BiometricForDanger.Get()
	bioUnavailable := bioRequired && hooks.AuthenticateBiometric == nil
	if bioUnavailable {
		ui.Text("Biometric verification is required but unavailable on this device. This action is disabled.").Style(s.FontSize(12), s.TextColor(p.Danger))
	}
	pending := st.ConfirmPending.Get()
	btnLabel := "Discard · " + hostName
	if IsUntrackedChange(c) {
		btnLabel = "Delete · " + hostName
	}
	if pending {
		btnLabel = "Waiting for verification…"
	}

	dangerBtn(p, btnLabel, !canDiscard || bioUnavailable || pending, func() {
		runDiscard := func() {
			cur := ui.Untrack(read)
			if cur.Target.Key != capturedTarget.Key || !cur.CanWrite || cur.Busy != "" {
				st.LocalError.Set("Repository changed. No changes were discarded.")
				return
			}
			hooks.light()
			if act.Discard != nil {
				act.Discard(capturedTarget, capturedPath)
			}
			st.CloseAllSheets()
		}
		if bioRequired && hooks.AuthenticateBiometric != nil {
			token := st.BeginConfirm(capturedTarget.Key)
			if token == 0 {
				return
			}
			hooks.AuthenticateBiometric("Discard unstaged changes on "+hostName+"?", func(err error) {
				if !st.ConsumeConfirm(token, capturedTarget.Key) {
					return
				}
				if err != nil {
					st.LocalError.Set("Biometric verification failed: " + err.Error())
					return
				}
				runDiscard()
			})
			return
		}
		runDiscard()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderDiscardHunkConfirmSheet(p theme.Palette, read func() mobile.State, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	capturedTarget := st.CapturedTarget
	capturedFile := st.SheetHunkFile
	capturedIdx := st.SheetHunkIndex

	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Text(fmt.Sprintf("%s · Hunk #%d", capturedFile.Path, capturedIdx+1)).Style(
		s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
	)
	ui.Text("Permanently discard unstaged changes in this hunk? This can't be undone.").Style(s.FontSize(13), s.TextColor(p.TextSecondary))

	bioRequired := st.BiometricForDanger.Get()
	bioUnavailable := bioRequired && hooks.AuthenticateBiometric == nil
	if bioUnavailable {
		ui.Text("Biometric verification is required but unavailable on this device. This action is disabled.").Style(s.FontSize(12), s.TextColor(p.Danger))
	}
	pending := st.ConfirmPending.Get()
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key || capturedFile.Staged || capturedFile.Commit != "" || bioUnavailable || pending
	btnLabel := "Discard Hunk · " + hostName
	if pending {
		btnLabel = "Waiting for verification…"
	}

	dangerBtn(p, btnLabel, disabled, func() {
		run := func() {
			cur := ui.Untrack(read)
			if cur.Target.Key != capturedTarget.Key || !cur.CanWrite || cur.Busy != "" {
				st.LocalError.Set("Repository changed. The hunk was kept.")
				return
			}
			hooks.light()
			if act.DiscardHunk != nil {
				act.DiscardHunk(capturedTarget, capturedFile, capturedIdx)
			}
			st.CloseAllSheets()
		}
		if bioRequired && hooks.AuthenticateBiometric != nil {
			token := st.BeginConfirm(capturedTarget.Key)
			if token == 0 {
				return
			}
			hooks.AuthenticateBiometric("Discard this unstaged hunk on "+hostName+"?", func(err error) {
				if !st.ConsumeConfirm(token, capturedTarget.Key) {
					return
				}
				if err != nil {
					st.LocalError.Set("Biometric verification failed: " + err.Error())
					return
				}
				run()
			})
			return
		}
		run()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderAbortConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	opName := "Git operation"
	switch state.Operation.Kind {
	case model.OpMerge:
		opName = "Merge"
	case model.OpRebase:
		opName = "Rebase"
	case model.OpCherryPick:
		opName = "Cherry-pick"
	case model.OpRevert:
		opName = "Revert"
	}
	ui.Text(fmt.Sprintf("Abort %s on %s? Manual conflict resolutions will be lost. This can't be undone.", opName, hostName)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	drifted := state.Target != capturedTarget || !state.Operation.InProgress ||
		(st.SheetOpKind != "" && state.Operation.Kind != st.SheetOpKind) ||
		(st.SheetOpSHA != "" && state.Operation.CurrentSHA != st.SheetOpSHA)
	if drifted {
		ui.Text("Repository state changed. Reopen to confirm.").Style(s.FontSize(12.5), s.TextColor(p.Danger))
	}
	disabled := !state.CanWrite || state.Busy != "" || drifted
	dangerBtn(p, "Abort · "+hostName, disabled, func() {
		if act.Abort != nil {
			act.Abort(capturedTarget)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderSkipConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	if state.Operation.CurrentSHA != "" {
		commitLine := state.Operation.CurrentSHA
		if state.Operation.CurrentSubject != "" {
			commitLine += " · " + state.Operation.CurrentSubject
		}
		ui.Text(commitLine).Style(
			s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
		)
	}
	ui.Text(fmt.Sprintf("Skip this commit on %s and continue? The commit's changes will be dropped from the sequence.", hostName)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	canSkip := state.Operation.InProgress && (state.Operation.Kind == model.OpRebase || state.Operation.Kind == model.OpCherryPick || state.Operation.Kind == model.OpRevert)
	drifted := state.Target != capturedTarget || !canSkip ||
		(st.SheetOpKind != "" && state.Operation.Kind != st.SheetOpKind) ||
		(st.SheetOpSHA != "" && state.Operation.CurrentSHA != st.SheetOpSHA)
	if drifted {
		ui.Text("Repository state changed. Reopen to confirm.").Style(s.FontSize(12.5), s.TextColor(p.Danger))
	}
	disabled := !state.CanWrite || state.Busy != "" || drifted || act.Skip == nil
	dangerBtn(p, "Skip Commit · "+hostName, disabled, func() {
		if act.Skip != nil {
			act.Skip(capturedTarget)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderResolveConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	filePath := st.SheetResolvePath
	res := st.SheetResolveKind
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))

	c, _, ok := ChangeByPath(state.Changes, filePath)
	var conflict *model.ConflictDiff
	if state.Diff != nil && state.Diff.Path == filePath {
		conflict = state.Diff.Conflict
	}
	liveCode := mobileConflictCode(c, conflict)

	drifted := state.Target != capturedTarget ||
		!ok ||
		!IsConflictedChange(state, filePath) ||
		liveCode != st.SheetResolveCode ||
		state.Operation.Kind != st.SheetResolveOpKind ||
		state.Operation.CurrentSHA != st.SheetResolveOpSHA
	if !drifted && (st.SheetResolveOursOID != "" || st.SheetResolveTheirsOID != "") {
		if conflict == nil || conflict.Ours.BlobOID != st.SheetResolveOursOID || conflict.Theirs.BlobOID != st.SheetResolveTheirsOID {
			drifted = true
		}
	}

	ui.Text(filePath).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
	if drifted {
		ui.Text("Repository state changed. Reopen to confirm.").Style(
			s.FontSize(13), s.TextColor(p.Danger),
		)
		secondaryBtn(p, "Close", false, st.CloseAllSheets).Style(s.Width(s.Fill))
		return
	}
	if blockReason := unverifiedConflictReason(filePath, c, state.Diff); blockReason != "" {
		ui.Text(blockReason).Style(
			s.FontSize(13), s.TextColor(p.Modified),
		)
		secondaryBtn(p, "Close", false, st.CloseAllSheets).Style(s.Width(s.Fill))
		return
	}

	meta := mobileConflictAction(state, filePath, c, conflict, res)
	ui.Text(meta.consequence).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
	disabled := !state.CanWrite || state.Busy != "" || state.File.Commit != "" || act.ResolveConflict == nil
	btnLabel := meta.confirmVerb + " · " + hostName
	if meta.danger {
		dangerBtn(p, btnLabel, disabled, func() {
			if act.ResolveConflict != nil {
				act.ResolveConflict(capturedTarget, filePath, res)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
	} else {
		primaryBtn(p, btnLabel, disabled, func() {
			if act.ResolveConflict != nil {
				act.ResolveConflict(capturedTarget, filePath, res)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
	}
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderStashAndSwitchConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	capturedBranch := st.SheetBranchName
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text("Reapply changes after switching").Style(s.FontSize(14), s.TextColor(p.TextPrimary))
		mobileui.Switch(st.StashSwitchReapply, "Reapply stashed changes")
	})
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key || capturedBranch == ""
	ui.DynamicOn(st.StashSwitchReapply.Get, func(reapply bool) {
		msg := fmt.Sprintf("Uncommitted changes: %d. Stash your changes and switch to %s?", len(state.Changes), capturedBranch)
		btnLabel := "Stash & Switch · " + hostName
		if reapply {
			msg = fmt.Sprintf("Uncommitted changes: %d. Stash, switch to %s, and reapply automatically? If conflicts occur, the stash is preserved.", len(state.Changes), capturedBranch)
			btnLabel = "Stash & Reapply · " + hostName
		}
		ui.Text(msg).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
		primaryBtn(p, btnLabel, disabled, func() {
			if act.StashAndSwitch != nil {
				act.StashAndSwitch(capturedTarget, capturedBranch, reapply)
			}
			st.CloseAllSheets()
		}).Style(s.Width(s.Fill))
	})
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderDropStashConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	idx := st.SheetStashIndex
	label := st.SheetStashLabel
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	desc := fmt.Sprintf("On %s, permanently drop stash@{%d}?", hostName, idx)
	if label != "" {
		desc += "\n" + label
	}
	ui.Text(desc).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key
	dangerBtn(p, "Drop Stash · "+hostName, disabled, func() {
		if act.DropStash != nil {
			act.DropStash(capturedTarget, idx)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderCommitOpConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	sha := st.SheetCommitSHA
	op := st.SheetCommitOp
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	baseDisabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key

	if op == "checkout" && len(st.SheetCommitBranches) > 0 {
		branches := st.SheetCommitBranches
		choiceRow := func(value, accessLabel, title, sub, badge string, badgeFG, badgeBG s.Color) {
			selected := st.SheetCheckoutChoice.Get() == value
			bg, border := p.BgPane, p.BorderHairline
			if selected {
				bg, border = p.AccentSubtle, p.Accent
			}
			ui.ButtonBase().Label(accessLabel).AccessSelected(selected).OnClick(func() {
				st.SheetCheckoutChoice.Set(value)
			}).Style(
				s.Width(s.Fill), s.MinHeight(48), s.Padding(8, 12), s.Gap(8), s.Radius(8),
				s.Align(s.Center), s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
				s.Hover(s.Background(p.BgHover)),
			).Children(func() {
				ring := p.BorderStrong
				if selected {
					ring = p.Accent
				}
				ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.NoShrink(true),
					s.BorderWidth(1.5), s.BorderColor(ring), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if selected {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Accent))
					}
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.Text(title).Style(
							s.Font(theme.FontMono), s.FontSize(13), s.FontWeight(s.Semibold),
							s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
						)
						if badge != "" {
							pillBadge(p, badge, badgeFG, badgeBG)
						}
					})
					if sub != "" {
						ui.Text(sub).Style(s.FontSize(11.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
					}
				})
			})
		}
		ui.DynamicOn(st.SheetCheckoutChoice.Get, func(choice string) {
			for _, b := range branches {
				val := branchSwitchRef(b)
				badge, fg, bg := "Local", p.Accent, p.AccentSubtle
				sub := "Switch HEAD to this branch"
				if b.IsRemote {
					badge, fg, bg = "Remote", p.HostRemote, p.HostRemoteSubtle
					sub = "Track local branch " + branchCheckoutLocalName(b)
				}
				if wtPath := app.FindBranchWorktree(state.Repo.Worktrees, branchCheckoutLocalName(b), state.Target.Key.Path); wtPath != "" {
					badge, fg, bg = "Worktree", p.WorktreeBadge, p.WorktreeBadgeBg
					sub = "Checked out · " + wtPath
				}
				choiceRow(val, "Select branch "+b.Name, b.Name, sub, badge, fg, bg)
			}
			choiceRow("", "Select detached HEAD", "Detached HEAD", "Check out commit "+ShortSHA(sha), "", p.TextMuted, p.BgControl)

			if choice != "" {
				var picked model.BranchInfo
				for _, b := range branches {
					if branchSwitchRef(b) == choice {
						picked = b
						break
					}
				}
				otherWTPath := app.FindBranchWorktree(state.Repo.Worktrees, branchCheckoutLocalName(picked), state.Target.Key.Path)
				if otherWTPath != "" {
					ui.Text(fmt.Sprintf("Branch %s is checked out in %s.", picked.Name, otherWTPath)).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
					primaryBtn(p, "Open Worktree", baseDisabled, func() {
						st.CloseAllSheets()
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: otherWTPath}, state, act)
					}).Style(s.Width(s.Fill))
				} else if len(state.Changes) > 0 {
					ui.Text(fmt.Sprintf("Uncommitted changes: %d. Stash your changes before switching to %s?", len(state.Changes), picked.Name)).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
					primaryBtn(p, "Stash & Switch…", baseDisabled, func() {
						st.SheetBranchName = choice
						st.OpenSheet(SheetStashAndSwitchConfirm, capturedTarget)
					}).Style(s.Width(s.Fill))
				} else {
					btnLabel := "Check Out Branch · " + hostName
					if picked.IsRemote {
						btnLabel = "Check Out & Track · " + hostName
					}
					primaryBtn(p, btnLabel, baseDisabled, func() {
						if act.Switch != nil {
							act.Switch(capturedTarget, choice)
						}
						st.CloseAllSheets()
					}).Style(s.Width(s.Fill))
				}
				return
			}

			ui.Text(fmt.Sprintf("Check out %s with a detached HEAD?", ShortSHA(sha))).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
			dirty := len(state.Changes) > 0
			if dirty {
				ui.Text("Commit or stash your changes first.").Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.BannerWarnBg),
					s.FontSize(12), s.TextColor(p.BannerWarnText),
				)
			}
			primaryBtn(p, "Check Out (Detached HEAD) · "+hostName, baseDisabled || sha == "" || dirty, func() {
				if act.CheckoutCommit != nil {
					act.CheckoutCommit(capturedTarget, sha)
				}
				st.CloseAllSheets()
			}).Style(s.Width(s.Fill))
		})
		secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
		return
	}

	var desc, btnLabel string
	switch op {
	case "checkout":
		desc = fmt.Sprintf("Check out %s with a detached HEAD?", ShortSHA(sha))
		btnLabel = "Check Out · " + hostName
	case "cherry-pick":
		desc = fmt.Sprintf("Cherry-pick %s onto the current branch?", ShortSHA(sha))
		btnLabel = "Cherry-pick · " + hostName
	default:
		desc = fmt.Sprintf("Create a new commit to revert %s?", ShortSHA(sha))
		btnLabel = "Revert · " + hostName
	}
	ui.Text(desc).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
	if op == "cherry-pick" || op == "revert" {
		checkKind := model.ConflictCheckCherryPick
		if op == "revert" {
			checkKind = model.ConflictCheckRevert
		}
		if req := state.ConflictCheckRequest; req != nil && req.Kind == checkKind && req.CommitHash == sha {
			renderMobileConflictBanner(p, checkKind, "", state.ConflictCheckLoading, state.ConflictCheck)
		}
	}
	dirty := len(state.Changes) > 0
	if dirty {
		ui.Text("Commit or stash your changes first.").Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.BannerWarnBg),
			s.FontSize(12), s.TextColor(p.BannerWarnText),
		)
	}
	disabled := baseDisabled || sha == "" || dirty
	primaryBtn(p, btnLabel, disabled, func() {
		switch op {
		case "checkout":
			if act.CheckoutCommit != nil {
				act.CheckoutCommit(capturedTarget, sha)
			}
		case "cherry-pick":
			if act.CherryPick != nil {
				act.CherryPick(capturedTarget, sha)
			}
		case "revert":
			if act.Revert != nil {
				act.Revert(capturedTarget, sha)
			}
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderMobileConflictBanner(p theme.Palette, kind model.ConflictCheckKind, strategy model.MergeStrategy, loading bool, res *model.ConflictCheckResult) {
	summary := app.SummarizeConflictCheck(kind, strategy, loading, res)
	switch summary.Tone {
	case app.ConflictToneLoading:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Radius(8),
			s.Background(p.BgControl), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text(summary.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.TextMuted))
		})
	case app.ConflictToneClean:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Radius(8),
			s.Background(p.HealthOK.Alpha(0.10)), s.BorderWidth(1), s.BorderColor(p.HealthOK.Alpha(0.28)),
		).Children(func() {
			icCheckCircle.at(14, p.HealthOK)
			ui.Text(summary.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
		})
	case app.ConflictToneWarn:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Start), s.Radius(8),
			s.Background(p.BannerWarnBg), s.BorderWidth(1), s.BorderColor(p.BannerWarnBorder),
		).Children(func() {
			icWarn.at(14, p.BannerWarnText)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(summary.Text).Style(s.Width(s.Fill), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText))
				if files := app.FormatConflictFilesInline(summary.Files, 3); files != "" {
					ui.Text(files).Style(s.Width(s.Fill), s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
		})
	case app.ConflictToneNeutral:
		ui.Text(summary.Text).Style(s.FontSize(12), s.TextColor(p.TextMuted))
	}
}

func renderRemoveWorktreeConfirmSheet(p theme.Palette, read func() mobile.State, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	capturedTarget := st.CapturedTarget
	capturedWTPath := st.SheetWorktreePath
	capturedBranch := st.SheetBranchName

	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Text(fmt.Sprintf("On %s, remove worktree “%s”?\nPath: %s\nOnly the clean, inactive worktree directory will be removed. The branch will be kept.", hostName, capturedBranch, capturedWTPath)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	bioRequired := st.BiometricForDanger.Get()
	bioUnavailable := bioRequired && hooks.AuthenticateBiometric == nil
	if bioUnavailable {
		ui.Text("Biometric verification is required but unavailable on this device. This action is disabled.").Style(s.FontSize(12), s.TextColor(p.Danger))
	}
	pending := st.ConfirmPending.Get()
	disabled := !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key || bioUnavailable || pending
	btnLabel := "Remove · " + hostName
	if pending {
		btnLabel = "Waiting for verification…"
	}

	dangerBtn(p, btnLabel, disabled, func() {
		run := func() {
			cur := ui.Untrack(read)
			if cur.Target.Key != capturedTarget.Key || !cur.CanWrite || cur.Busy != "" {
				st.LocalError.Set("Repository changed. The worktree was kept.")
				return
			}
			if act.RemoveWorktree != nil {
				act.RemoveWorktree(capturedTarget, capturedWTPath)
			}
			st.CloseAllSheets()
		}
		if bioRequired && hooks.AuthenticateBiometric != nil {
			token := st.BeginConfirm(capturedTarget.Key)
			if token == 0 {
				return
			}
			hooks.AuthenticateBiometric("Confirm removal of worktree "+capturedBranch, func(err error) {
				if !st.ConsumeConfirm(token, capturedTarget.Key) {
					return
				}
				if err != nil {
					st.LocalError.Set("Biometric verification failed: " + err.Error())
					return
				}
				run()
			})
			return
		}
		run()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderDeleteBranchConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedTarget := st.CapturedTarget
	capturedBranch := st.SheetBranchName
	capturedRef := st.SheetBranchRef
	if capturedRef == "" {
		capturedRef = capturedBranch
	}
	targetContextCard(p, state, capturedTarget)
	hostName := HostDisplayName(HostByID(state.Hosts, capturedTarget.Key.HostID))
	ui.Text(fmt.Sprintf("On %s, delete local branch “%s”? Only merged branches can be deleted.", hostName, capturedBranch)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	dangerBtn(p, "Delete Branch · "+hostName, !state.CanWrite || state.Busy != "" || state.Target.Key != capturedTarget.Key, func() {
		if act.DeleteBranch != nil {
			act.DeleteBranch(capturedTarget, capturedRef)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderRemoveHostConfirmSheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	capturedHostID := st.SheetHostID
	h := HostByID(state.Hosts, capturedHostID)
	name := HostDisplayName(h)
	ui.Text(fmt.Sprintf("Remove “%s” from this device? You'll need to pair again to access its repositories.", name)).Style(
		s.FontSize(13), s.TextColor(p.TextSecondary),
	)
	dangerBtn(p, "Remove · "+name, false, func() {
		if act.RemoveHost != nil {
			act.RemoveHost(capturedHostID)
		}
		st.CloseAllSheets()
	}).Style(s.Width(s.Fill))
	secondaryBtn(p, "Cancel", false, st.PopSheet).Style(s.Width(s.Fill))
}

func renderPairSheet(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	if st.scanner == nil && !st.scannerFailed && !st.suspended &&
		st.Sheet.Peek() == SheetPair && st.SheetOpen.Peek() &&
		st.ActiveInvitationID.Peek() == 0 && hooks.StartQRScanner != nil {
		st.scannerSeq++
		mySeq := st.scannerSeq
		sc, err := hooks.StartQRScanner(func(code string) {
			if st.scannerSeq != mySeq || st.suspended ||
				st.Sheet.Peek() != SheetPair || !st.SheetOpen.Peek() ||
				st.ActiveInvitationID.Peek() != 0 {
				return
			}
			trimmed := strings.TrimSpace(code)
			if !strings.HasPrefix(strings.ToLower(trimmed), "grove-pair://") {
				return
			}
			st.StopScanner()
			st.CloseAllSheets()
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
		ui.Text("Point the camera at the pairing QR code in Grove on your computer.").Style(s.FontSize(12.5), s.TextColor(p.TextSecondary), s.TextAlign(s.Center))
	} else {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(18, 12), s.Gap(8), s.Radius(10),
			s.Background(p.BgInput), s.Align(s.Center),
		).Children(func() {
			icQRScan.at(40, p.Accent)
			ui.Text("Scan the QR code or paste an invite").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
			ui.Text("On your computer, open Settings → Hosts & Roots in Grove and generate a pairing invite. It expires in 120 seconds.").Style(s.FontSize(12), s.TextColor(p.TextMuted), s.TextAlign(s.Center))
		})
	}

	ui.Text("Paste pairing invite").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	ui.TextInput(st.PairURIInput).Placeholder("grove-pair://host:port?fp=...&s=...").Label("Pairing invite").
		Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))

	ui.Dynamic(func() {
		uri := strings.TrimSpace(st.PairURIInput.Get())
		primaryBtn(p, "Review Invite", uri == "", func() {
			val := strings.TrimSpace(st.PairURIInput.Peek())
			if !strings.HasPrefix(strings.ToLower(val), "grove-pair://") {
				st.LocalError.Set("The invite must start with grove-pair://")
				return
			}
			st.PairURIInput.Set("")
			st.CloseAllSheets()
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
				ui.Column().Role(ui.RoleDialog).Label("Verify Computer Fingerprint").OnClick(func() {}).
					Style(
						s.Width(s.Fill), s.MaxWidth(480), s.MaxHeight(s.Percent(100)),
						s.Background(p.BgElevated), s.Radius(18, 18, 0, 0),
						s.BorderWidth(1, 1, 0, 1), s.BorderColor(p.BorderStrong),
						s.Padding(12, 16, 16, 16), s.Gap(8), s.Overflow(s.Clip),
					).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true)).Children(func() {
							ui.Text("Verify Computer Fingerprint").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
							iconBtn(p, icClose, 18, p.TextSecondary, "Cancel pairing", false, cancel)
						})
						ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 8, 0)).Children(func() {
								ui.Text("Before connecting with Ed25519 mTLS, verify the address and certificate fingerprint against your computer.").Style(s.FontSize(13), s.TextColor(p.TextSecondary))
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(4), s.Radius(8), s.Background(p.HostRemoteSubtle)).Children(func() {
									ui.Text("Remote address").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(p.HostRemote))
									ui.Text(invAddr).Style(s.Font(theme.FontMono), s.FontSize(13), s.TextColor(p.TextPrimary))
								})
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8), s.Background(p.BgInput)).Children(func() {
									ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
										icShieldCheck.at(16, p.Accent)
										ui.Text("SHA-256 fingerprint").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
									})
									ui.Text(FormatFingerprint(invFP)).Style(s.Width(s.Fill), s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
								})
								ui.TextInput(st.HostNameInput).Placeholder("Host name (defaults to address)").Label("Host name").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
								ui.TextInput(st.HostRootsInput).Placeholder("Shared folders (comma-separated, optional)").Label("Shared folders").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextPrimary))
								ui.Dynamic(func() {
									state := read()
									primaryBtn(p, "Confirm Pairing", state.Busy != "", func() {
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
								secondaryBtn(p, "Cancel", false, cancel).Style(s.Width(s.Fill))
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
				ui.Column().Role(ui.RoleDialog).Label("Remote Credentials").OnClick(func() {}).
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
							iconBtn(p, icClose, 18, p.TextSecondary, "Cancel credential request", false, cancel)
						})
						ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 8, 0)).Children(func() {
								ui.Text("Remote Git Authentication").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
								ui.Text(prompt.Text).Style(s.Font(theme.FontMono), s.FontSize(12.5), s.TextColor(p.TextSecondary))
								ui.TextInput(st.AskPassInput).Password(prompt.Secret).Placeholder("Sent directly to the host and never saved").
									OnSubmit(submit).Label("Remote credentials").
									Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(8), s.Background(p.BgInput), s.FontSize(14), s.TextColor(p.TextPrimary))
								primaryBtn(p, "Submit Credentials", false, submit).Style(s.Width(s.Fill))
								secondaryBtn(p, "Cancel", false, cancel).Style(s.Width(s.Fill))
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
	activeIdx, activeSheet := activeTableSheet(table, st.TableSheet.Get())
	if len(table.Sheets) > 1 {
		ui.Text("Sheet").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
		for i, sh := range table.Sheets {
			name := sh.Name
			selected := i == activeIdx
			sheetItemRow(p, icFile, name, fmt.Sprintf("+%d −%d ~%d", sh.Added, sh.Removed, sh.Modified), selected, false, false, func() {
				if selected {
					icCheck.at(16, p.Accent)
				}
			}, func() {
				st.TableSheet.Set(name)
				st.CloseAllSheets()
			})
		}
	}

	ui.Text("Header format").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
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
			st.CloseAllSheets()
		})
	}

	if activeSheet != nil && len(activeSheet.Columns) > 0 {
		ui.Text("Row alignment").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
		sheetItemRow(p, icCheck, "Match by row number instead of key", "", state.Options.AlignByRow, false, false, func() {
			if state.Options.AlignByRow {
				icCheck.at(16, p.Accent)
			}
		}, func() {
			if act.ShowFile != nil {
				next := state.Options
				next.AlignByRow = !next.AlignByRow
				act.ShowFile(state.Target, state.File, next)
			}
			st.CloseAllSheets()
		})
		for _, col := range activeSheet.Columns {
			colName := col.Name
			if colName == "" {
				continue
			}
			isKey := !state.Options.AlignByRow && (len(state.Options.Keys) > 0 && state.Options.Keys[0] == colName || (len(state.Options.Keys) == 0 && activeSheet.KeyColumn == colName))
			sheetItemRow(p, icBranch, "Key: "+colName, "", isKey, false, false, func() {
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
				st.CloseAllSheets()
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
	pinLabel := "Pin Repository"
	if isPinned {
		pinLabel = "Unpin"
	}

	ui.Column().Style(
		s.Width(s.Fill), s.Padding(8, 10), s.Gap(3), s.Radius(8), s.Background(p.HostRemoteSubtle),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			if h != nil {
				hostColorDot(p, h.Meta.ID, 8)
			}
			ui.Text(HostDisplayName(h)).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.HostRemote))
		})
		ui.Text(key.Path).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
	})

	isCurrent := state.Target.Key == key && !state.Loading
	fetchDisabled := !hostOnline || state.Busy != "" || (isCurrent && !state.CanWrite)
	pullDisabled := !hostOnline || state.Busy != "" || (isCurrent && (!state.CanWrite || state.Repo.Behind == 0 || len(state.Changes) > 0 || state.Repo.Ahead > 0))

	sheetItemRow(p, icPin, pinLabel, "", isPinned, false, false, nil, func() {
		if act.Pin != nil {
			act.Pin(key)
		}
		st.CloseAllSheets()
	})
	sheetItemRow(p, icFetch, "Open and Fetch", "Fetch after switching repositories", false, false, fetchDisabled, nil, func() {
		if isCurrent {
			if act.Fetch != nil {
				act.Fetch(state.Target)
			}
		} else if st.BeginSelect(key, state, act) {
			st.pendingRepo = pendingRepoAction{kind: pendingRepoFetch, key: key}
		}
		st.DrawerOpen.Set(false)
		st.CloseAllSheets()
	})
	pullSub := "Confirm a fast-forward pull after switching"
	if !hostOnline {
		pullSub = "Host offline"
	} else if isCurrent && len(state.Changes) > 0 {
		pullSub = "Commit or stash changes before pulling"
	} else if isCurrent && state.Repo.Ahead > 0 && state.Repo.Behind > 0 {
		pullSub = "Branches diverged. Can't fast-forward."
	} else if isCurrent && state.Repo.Behind == 0 {
		pullSub = "Already up to date"
	}
	sheetItemRow(p, icPull, "Open and Fast-Forward", pullSub, false, false, pullDisabled, nil, func() {
		if isCurrent {
			st.SheetPullStrategy = model.PullFFOnly
			st.PushSheet(SheetPullConfirm, state.Target)
		} else {
			if st.BeginSelect(key, state, act) {
				st.pendingRepo = pendingRepoAction{kind: pendingRepoPullFF, key: key}
			}
			st.DrawerOpen.Set(false)
			st.CloseAllSheets()
		}
	})
	sheetItemRow(p, icWorktree, "Branches, Stashes and Worktrees", "Switch repositories and open Branches", false, false, false, nil, func() {
		if isCurrent {
			st.Tab.Set(TabRefs)
		} else if st.BeginSelect(key, state, act) {
			st.pendingRepo = pendingRepoAction{kind: pendingRepoRefs, key: key}
		}
		st.DrawerOpen.Set(false)
		st.CloseAllSheets()
	})
	sheetItemRow(p, icCopy, "Copy Remote Path", key.Path, false, false, false, nil, func() {
		ctx.WriteClipboard(key.Path)
		st.LocalToast.Set("Remote path copied")
		st.CloseAllSheets()
	})
}

func mobileActionSupported(kind app.GitErrorActionKind) bool {
	switch kind {
	case app.ErrorActionPull,
		app.ErrorActionPullRebase,
		app.ErrorActionPullMerge,
		app.ErrorActionFetch,
		app.ErrorActionStash,
		app.ErrorActionViewConflicts,
		app.ErrorActionNewBranch,
		app.ErrorActionPush:
		return true
	default:
		return false
	}
}

func mobileActionDisabledReason(kind app.GitErrorActionKind, state mobile.State, target mobile.Target, act mobile.Actions) string {
	if kind == app.ErrorActionViewConflicts {
		return ""
	}
	if state.Target.Key != target.Key || state.Target.Version != target.Version || state.Target.Head != target.Head {
		return "Repository state changed. Reopen to confirm."
	}
	if !state.CanWrite || state.Busy != "" {
		return "Host is busy or read-only right now."
	}
	switch kind {
	case app.ErrorActionPull, app.ErrorActionPullRebase, app.ErrorActionPullMerge:
		if state.Upstream == "" {
			return "No upstream tracking branch configured."
		}
		if len(state.Changes) > 0 {
			return "Commit or stash your changes before pulling on mobile."
		}
		if act.Pull == nil {
			return "Pull is unavailable right now."
		}
	case app.ErrorActionFetch:
		if act.Fetch == nil {
			return "Fetch is unavailable right now."
		}
	case app.ErrorActionPush:
		if !state.CanPush {
			if state.PushDisabledReason != "" {
				return state.PushDisabledReason
			}
			return "Push is unavailable on this branch."
		}
		if act.Push == nil {
			return "Push is unavailable right now."
		}
	}
	return ""
}

func runMobileRecoveryAction(kind app.GitErrorActionKind, st *UIState, target mobile.Target, act mobile.Actions) {
	switch kind {
	case app.ErrorActionPull, app.ErrorActionPullRebase:
		if act.Pull != nil {
			act.Pull(target, model.PullRebase)
		}
		st.CloseAllSheets()
	case app.ErrorActionPullMerge:
		if act.Pull != nil {
			act.Pull(target, model.PullMerge)
		}
		st.CloseAllSheets()
	case app.ErrorActionFetch:
		if act.Fetch != nil {
			act.Fetch(target)
		}
		st.CloseAllSheets()
	case app.ErrorActionPush:
		if act.Push != nil {
			act.Push(target)
		}
		st.CloseAllSheets()
	case app.ErrorActionStash:
		st.OpenSheet(SheetSaveStash, target)
	case app.ErrorActionNewBranch:
		st.OpenSheet(SheetCreateBranch, target)
	case app.ErrorActionViewConflicts:
		st.Tab.Set(TabChanges)
		st.FocusDiff.Set(false)
		st.CloseAllSheets()
	}
}

func renderErrorRecoverySheet(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	target := st.CapturedTarget
	targetContextCard(p, state, target)

	diag := state.ErrorDiagnosis
	if diag == nil {
		if state.Error != "" {
			ui.Text(state.Error).Style(s.FontSize(13.5), s.TextColor(p.Danger))
		}
		secondaryBtn(p, "Close", false, st.PopSheet).Style(s.Width(s.Fill))
		return
	}

	hostName := HostDisplayName(HostByID(state.Hosts, target.Key.HostID))
	drifted := state.Target.Key != target.Key || state.Target.Version != target.Version || state.Target.Head != target.Head
	if drifted {
		ui.Text("Repository state changed. Reopen to confirm.").Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(6), s.Background(p.BannerWarnBg),
			s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText),
		)
	}

	summaryColor := p.Danger
	if diag.Severity == "warn" {
		summaryColor = p.BannerWarnText
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(state.Error).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(summaryColor))
		if dest := diag.TargetDestination(); dest != "" {
			src := diag.TargetBranch
			if src == "" {
				src = target.Branch
			}
			refText := dest
			if src != "" {
				refText = src + " → " + dest
			}
			ui.Text(refText).Style(
				s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary),
				s.Padding(3, 8), s.Radius(6), s.Background(p.BgInset), s.AlignSelf(s.Start),
			)
		}
		if diag.Hint != "" {
			ui.Text(diag.Hint).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
		}
	})

	var primaryOpts []app.GitErrorAction
	var secondaryOpts []app.GitErrorAction
	var desktopOnly []app.GitErrorAction
	for _, a := range diag.Actions {
		if !mobileActionSupported(a.Kind) {
			desktopOnly = append(desktopOnly, a)
			continue
		}
		if a.Secondary {
			secondaryOpts = append(secondaryOpts, a)
		} else {
			primaryOpts = append(primaryOpts, a)
		}
	}

	selectedKind := st.RecoveryChoice.Get()
	var selectedAction *app.GitErrorAction
	for i := range primaryOpts {
		if primaryOpts[i].Kind == selectedKind {
			selectedAction = &primaryOpts[i]
			break
		}
	}
	if selectedAction == nil && len(primaryOpts) > 0 {
		selectedAction = &primaryOpts[0]
	}

	if len(primaryOpts) >= 2 {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			for _, item := range primaryOpts {
				opt := item
				active := selectedAction != nil && selectedAction.Kind == opt.Kind
				borderCol, bgCol := p.BorderHairline, p.BgControl
				if active {
					borderCol, bgCol = p.Accent, p.AccentSubtle
				}
				ui.ButtonBase().Label(opt.Label).OnClick(func() {
					hooks.selection()
					st.RecoveryChoice.Set(opt.Kind)
				}).Style(
					s.Width(s.Fill), s.MinHeight(54), s.Padding(10, 12), s.Gap(10),
					s.Radius(10), s.Align(s.Center),
					s.Background(bgCol), s.BorderWidth(1), s.BorderColor(borderCol),
				).Children(func() {
					dotBg, dotBorder := p.BgElevated, p.BorderStrong
					if active {
						dotBg, dotBorder = p.Accent, p.Accent
					}
					ui.Box().Style(
						s.Width(16), s.Height(16), s.Radius(8), s.NoShrink(true),
						s.Background(dotBg), s.BorderWidth(2), s.BorderColor(dotBorder),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(opt.Label).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
						if opt.Description != "" {
							ui.Text(opt.Description).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
						}
						if opt.CommandHint != "" {
							ui.Text(opt.CommandHint).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted))
						}
					})
				})
			}
		})
	} else if selectedAction != nil && selectedAction.Description != "" {
		ui.Text(selectedAction.Description).Style(s.FontSize(12.5), s.TextColor(p.TextSecondary))
	}

	// Surface guard reason if selected action cannot currently run (e.g. dirty worktree or no upstream).
	var blockReason string
	if selectedAction != nil {
		blockReason = mobileActionDisabledReason(selectedAction.Kind, state, target, act)
		if blockReason != "" && !drifted {
			ui.Text(blockReason).Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Radius(6), s.Background(p.BannerWarnBg),
				s.FontSize(12), s.TextColor(p.BannerWarnText),
			)
		}
	}

	if len(desktopOnly) > 0 && len(primaryOpts) == 0 {
		msg := "Configure this setting on your desktop host, then retry."
		for _, a := range desktopOnly {
			if a.Kind == app.ErrorActionOpenGitAuth {
				msg = "Update Git/SSH credentials on your desktop host, then retry."
				break
			}
			if a.Kind == app.ErrorActionOpenLFS {
				msg = "Install or configure Git LFS on your desktop host, then retry."
				break
			}
		}
		ui.Text(msg).Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(6), s.Background(p.BgInset),
			s.FontSize(12.5), s.TextColor(p.TextSecondary),
		)
	}

	if diag.Detail != "" {
		detailsOpen := st.RecoveryDetailsOpen.Get()
		ctx := ui.Current()
		ui.Column().Style(
			s.Width(s.Fill), s.Radius(8), s.Background(p.BgInset),
			s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Overflow(s.Clip),
		).Children(func() {
			toggleLabel := "▸ Technical details"
			if detailsOpen {
				toggleLabel = "▾ Technical details"
			}
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.ButtonBase().Label(toggleLabel).OnClick(func() {
					st.RecoveryDetailsOpen.Set(!detailsOpen)
				}).Style(s.Grow(1), s.MinHeight(36), s.Align(s.Center)).Children(func() {
					ui.Text(toggleLabel).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary))
				})
				ui.ButtonBase().Label("Copy details").OnClick(func() {
					ctx.WriteClipboard(diag.Detail)
					st.LocalToast.Set("Diagnostics copied")
				}).Style(s.MinHeight(32), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Background(p.BgControl)).Children(func() {
					ui.Text("Copy").Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
				})
			})
			if detailsOpen {
				ui.Text(diag.Detail).Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Font(theme.FontMono), s.FontSize(11),
					s.TextColor(p.TextSecondary), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
				)
			}
		})
	}

	if selectedAction != nil {
		chosen := *selectedAction
		confirmLabel := chosen.Label
		if hostName != "" && chosen.Kind != app.ErrorActionViewConflicts {
			confirmLabel = chosen.Label + " · " + hostName
		}
		primaryBtn(p, confirmLabel, blockReason != "", func() {
			runMobileRecoveryAction(chosen.Kind, st, target, act)
		}).Style(s.Width(s.Fill))

		// Offer Stash Changes shortcut when a dirty worktree blocks Pull on mobile.
		isPull := chosen.Kind == app.ErrorActionPull || chosen.Kind == app.ErrorActionPullRebase || chosen.Kind == app.ErrorActionPullMerge
		if isPull && len(state.Changes) > 0 && state.CanWrite && state.Busy == "" && !drifted {
			secondaryBtn(p, "Stash Changes…", false, func() {
				st.OpenSheet(SheetSaveStash, target)
			}).Style(s.Width(s.Fill))
		}
	}

	for _, item := range secondaryOpts {
		sec := item
		secReason := mobileActionDisabledReason(sec.Kind, state, target, act)
		secondaryBtn(p, sec.Label, secReason != "", func() {
			runMobileRecoveryAction(sec.Kind, st, target, act)
		}).Style(s.Width(s.Fill))
	}

	cancelLabel := "Cancel"
	if selectedAction == nil && len(secondaryOpts) == 0 {
		cancelLabel = "Close"
	}
	secondaryBtn(p, cancelLabel, false, st.PopSheet).Style(s.Width(s.Fill))
}
