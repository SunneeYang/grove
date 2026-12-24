package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func branchSwitchRef(b model.BranchInfo) string {
	if b.FullRef != "" {
		return b.FullRef
	}
	return b.Name
}

func branchCheckoutLocalName(b model.BranchInfo) string {
	if b.FullRef != "" {
		if name := app.CheckoutLocalName(b); name != "" {
			return name
		}
	}
	if b.IsRemote {
		_, local, ok := strings.Cut(b.Name, "/")
		if ok && local != "" {
			return local
		}
	}
	return b.Name
}

func worktreeRemoveDisabledReason(w model.WorktreeInfo, isCurrent bool) string {
	switch {
	case isCurrent:
		return "Can't remove the current worktree"
	case w.IsMain:
		return "The primary worktree cannot be removed."
	case w.IsDirty:
		return "Uncommitted changes"
	case w.Locked:
		return "Locked worktree"
	case w.IsPrunable:
		return "Path unavailable"
	case w.IsDetached || w.Branch == "":
		return "Can't remove a worktree with a detached HEAD"
	default:
		return ""
	}
}

func refsView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	if state.Target.Key.Path == "" {
		renderNoRepoEmptyState(p, st, state, icBranch, "Select a repository to manage branches and stashes")
		return
	}

	writeOff := !state.CanWrite || state.Busy != ""
	var localBranches, remoteBranches []model.BranchInfo
	for _, b := range state.Branches {
		if b.IsRemote {
			if strings.HasSuffix(b.Name, "/HEAD") {
				continue
			}
			remoteBranches = append(remoteBranches, b)
		} else {
			localBranches = append(localBranches, b)
		}
	}

	selKind := st.SelectedRefKind.Get()
	selID := st.SelectedRefID.Get()

	ui.ScrollView().TrackScroll(st.RefsScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		// 1. Local Branches
		sectionBar(p, "Local Branches", len(localBranches), func() {
			bulkActionBtn(p, "+ New Branch", writeOff, func() {
				hooks.selection()
				st.BranchNameInput.Set("")
				st.OpenSheet(SheetCreateBranch, state.Target)
			})
		})
		if len(localBranches) == 0 {
			ui.Text("No local branches").Style(s.Padding(10, 14), s.FontSize(12.5), s.TextColor(p.TextMuted))
		}
		for _, br := range localBranches {
			b := br
			otherWTPath := app.FindBranchWorktree(state.Repo.Worktrees, branchCheckoutLocalName(b), state.Target.Key.Path)
			isSel := unfolded && selKind == "branch" && selID == b.Name
			bg := p.BgPane
			if isSel || b.IsCurrent {
				bg = p.AccentSubtle
			}

			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(54), s.Padding(0, 4, 0, 0), s.Align(s.Center),
				s.NoShrink(true), s.Background(bg),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				if b.IsCurrent || isSel {
					ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
				}
				ui.ButtonBase().Label("Local branch "+b.Name).AccessSelected(b.IsCurrent).OnClick(func() {
					hooks.selection()
					st.SelectedRefKind.Set("branch")
					st.SelectedRefID.Set(b.Name)
					if b.IsCurrent || writeOff {
						return
					}
					if otherWTPath != "" {
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: otherWTPath}, state, act)
						return
					}
					ref := branchSwitchRef(b)
					if len(state.Changes) > 0 {
						st.SheetBranchName = ref
						st.OpenSheet(SheetStashAndSwitchConfirm, state.Target)
						return
					}
					if act.Switch != nil {
						act.Switch(state.Target, ref)
					}
				}).Style(
					s.Grow(1), s.MinWidth(0), s.MinHeight(54), s.Padding(6, 4, 6, 12), s.Gap(8),
					s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				).Children(func() {
					icCol := p.TextSecondary
					if b.IsCurrent {
						icCol = p.Accent
					}
					icBranch.at(16, icCol)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							ui.Text(b.Name).Style(
								s.Font(theme.FontMono), s.FontSize(13), s.FontWeight(s.Semibold),
								s.TextColor(func() s.Color {
									if b.IsCurrent {
										return p.Accent
									}
									return p.TextPrimary
								}), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
							)
							if b.IsCurrent {
								pillBadge(p, "Current", p.Accent, p.AccentSubtle)
							}
						})
						sub := ShortSHA(b.HeadSHA)
						if b.Upstream != "" {
							sub += " · " + b.Upstream
						}
						if otherWTPath != "" {
							sub = "Checked out · " + otherWTPath
						}
						if sub != "" {
							ui.Text(sub).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
						}
					})
				})

				iconBtn(p, icPush, 15, p.Accent, "Push branch "+b.Name, writeOff, func() {
					hooks.selection()
					st.PreparePushSheet(state, branchSwitchRef(b))
					st.OpenSheet(SheetPushConfirm, state.Target)
				})
				if otherWTPath != "" {
					wtPath := otherWTPath
					ui.ButtonBase().Label("Open worktree "+b.Name).OnClick(func() {
						hooks.selection()
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: wtPath}, state, act)
					}).Style(
						s.MinHeight(36), s.Padding(0, 8), s.Radius(6), s.Background(p.WorktreeBadgeBg),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text("Open Worktree").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(p.WorktreeBadge), s.SingleLine(true))
					})
				} else if !b.IsCurrent {
					iconBtn(p, icTrash, 15, p.Danger, "Delete branch "+b.Name, writeOff, func() {
						st.SheetBranchName = b.Name
						st.SheetBranchRef = branchSwitchRef(b)
						st.OpenSheet(SheetDeleteBranchConfirm, state.Target)
					})
				}
			})
		}

		// 2. Remote Branches
		sectionBar(p, "Remote Branches", len(remoteBranches), nil)
		if len(remoteBranches) == 0 {
			ui.Text("No remote branches. Fetch to check for updates.").Style(s.Padding(10, 14), s.FontSize(12.5), s.TextColor(p.TextMuted))
		}
		for _, br := range remoteBranches {
			b := br
			localName := branchCheckoutLocalName(b)
			otherWTPath := app.FindBranchWorktree(state.Repo.Worktrees, localName, state.Target.Key.Path)
			isSel := unfolded && selKind == "remote" && selID == b.Name
			bg := p.BgPane
			if isSel {
				bg = p.AccentSubtle
			}

			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(50), s.Padding(0, 6, 0, 0), s.Align(s.Center),
				s.NoShrink(true), s.Background(bg),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				ui.ButtonBase().Label("Remote branch "+b.Name).AccessSelected(isSel).OnClick(func() {
					hooks.selection()
					st.SelectedRefKind.Set("remote")
					st.SelectedRefID.Set(b.Name)
					if writeOff {
						return
					}
					if otherWTPath != "" {
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: otherWTPath}, state, act)
						return
					}
					ref := branchSwitchRef(b)
					if len(state.Changes) > 0 {
						st.SheetBranchName = ref
						st.OpenSheet(SheetStashAndSwitchConfirm, state.Target)
						return
					}
					if act.Switch != nil {
						act.Switch(state.Target, ref)
					}
				}).Style(
					s.Grow(1), s.MinWidth(0), s.MinHeight(50), s.Padding(6, 4, 6, 12), s.Gap(8),
					s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				).Children(func() {
					icBranch.at(15, p.HostRemote)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(b.Name).Style(
							s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Medium),
							s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
						)
						if b.HeadSHA != "" {
							ui.Text(ShortSHA(b.HeadSHA)).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})
				})
				if otherWTPath != "" {
					wtPath := otherWTPath
					ui.ButtonBase().Label("Open worktree "+localName).OnClick(func() {
						hooks.selection()
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: wtPath}, state, act)
					}).Style(
						s.MinHeight(36), s.Padding(0, 8), s.Radius(6), s.Background(p.WorktreeBadgeBg),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text("Open Worktree").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(p.WorktreeBadge), s.SingleLine(true))
					})
				} else {
					pillBadge(p, "Check Out", p.HostRemote, p.HostRemoteSubtle)
				}
			})
		}

		// 3. Stashes
		sectionBar(p, "Stashes", len(state.Stashes), func() {
			bulkActionBtn(p, "+ Stash Changes", writeOff || len(state.Changes) == 0, func() {
				hooks.selection()
				st.StashMessageInput.Set("")
				st.StashIncludeUntracked.Set(true)
				st.OpenSheet(SheetSaveStash, state.Target)
			})
		})
		if state.StashError != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Align(s.Center),
				s.Background(p.DangerBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				icWarn.at(14, p.Danger)
				ui.Text("Could not load stashes: "+state.StashError).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Danger))
			})
		} else if len(state.Stashes) == 0 {
			ui.Text("No stashes").Style(s.Padding(10, 14), s.FontSize(12.5), s.TextColor(p.TextMuted))
		}
		for _, item := range state.Stashes {
			stItem := item
			refLabel := stItem.Ref
			if refLabel == "" {
				refLabel = fmt.Sprintf("stash@{%d}", stItem.Index)
			}
			msg := strings.TrimSpace(stItem.Message)
			if msg == "" {
				msg = refLabel
			}
			isSel := unfolded && selKind == "stash" && selID == refLabel
			bg := p.BgPane
			if isSel {
				bg = p.AccentSubtle
			}

			ui.Column().Style(
				s.Width(s.Fill), s.Padding(8, 12), s.Gap(6), s.NoShrink(true),
				s.Background(bg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				ui.ButtonBase().Label("Stash "+refLabel).OnClick(func() {
					hooks.selection()
					st.SelectedRefKind.Set("stash")
					st.SelectedRefID.Set(refLabel)
				}).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					icStash.at(16, p.TextSecondary)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(msg).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
						sub := refLabel
						if stItem.Branch != "" {
							sub += " · " + stItem.Branch
						}
						if !stItem.Date.IsZero() {
							sub += " · " + RelativeTimeZH(stItem.Date)
						}
						ui.Text(sub).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					smallActionBtn(p, "Apply", fmt.Sprintf("Apply stash %d", stItem.Index), p.Accent, p.AccentSubtle, writeOff, func() {
						hooks.light()
						if act.ApplyStash != nil {
							act.ApplyStash(state.Target, stItem.Index)
						}
					})
					smallActionBtn(p, "Apply & Delete", fmt.Sprintf("Apply & Delete stash %d", stItem.Index), p.TextPrimary, p.BgControl, writeOff, func() {
						hooks.light()
						if act.PopStash != nil {
							act.PopStash(state.Target, stItem.Index)
						}
					})
					smallActionBtn(p, "Drop", fmt.Sprintf("Drop stash %d", stItem.Index), p.Danger, p.DangerBg, writeOff, func() {
						hooks.selection()
						st.SheetStashIndex = stItem.Index
						st.SheetStashLabel = msg
						st.OpenSheet(SheetDropStashConfirm, state.Target)
					})
				})
			})
		}

		// 4. Worktrees
		sectionBar(p, "Worktrees", len(state.Repo.Worktrees), func() {
			bulkActionBtn(p, "+ New Worktree", writeOff, func() {
				hooks.selection()
				st.WTBranchInput.Set("")
				st.WTPathInput.Set("")
				st.WTNewBranch.Set(true)
				st.OpenSheet(SheetCreateWorktree, state.Target)
			})
		})
		for _, wt := range state.Repo.Worktrees {
			w := wt
			isCurrent := w.Path == state.Target.Key.Path
			bName := w.Branch
			if bName == "" {
				bName = ShortSHA(w.HeadSHA)
			}
			if bName == "" {
				bName = "(detached)"
			}
			disableReason := worktreeRemoveDisabledReason(w, isCurrent)
			canRemove := !writeOff && disableReason == ""
			isSel := unfolded && selKind == "worktree" && selID == w.Path
			bg := p.BgPane
			if isCurrent || isSel {
				bg = p.AccentSubtle
			}

			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(58), s.Padding(0, 4, 0, 0), s.Align(s.Center),
				s.NoShrink(true), s.Background(bg),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				if isCurrent || isSel {
					ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
				}
				ui.ButtonBase().Label("Worktree "+bName).AccessSelected(isCurrent).Disabled(w.IsPrunable).OnClick(func() {
					if w.IsPrunable {
						return
					}
					hooks.selection()
					st.SelectedRefKind.Set("worktree")
					st.SelectedRefID.Set(w.Path)
					if !isCurrent {
						st.BeginSelect(app.RepoKey{HostID: state.Target.Key.HostID, Path: w.Path}, state, act)
					}
				}).Style(
					s.Grow(1), s.MinWidth(0), s.MinHeight(58), s.Padding(6, 4, 6, 12), s.Gap(8),
					s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
					s.Disabled(s.Opacity(0.5)),
				).Children(func() {
					icCol := p.TextSecondary
					if isCurrent {
						icCol = p.Accent
					}
					icWorktree.at(16, icCol)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							ui.Text(bName).Style(
								s.Font(theme.FontMono), s.FontSize(13), s.FontWeight(s.Semibold),
								s.TextColor(func() s.Color {
									if isCurrent {
										return p.Accent
									}
									return p.TextPrimary
								}), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
							)
							if w.IsPrunable {
								pillBadge(p, "Prunable", p.BannerWarnText, p.BannerWarnBg)
							} else if isCurrent {
								pillBadge(p, "Current", p.Accent, p.AccentSubtle)
							} else if w.IsMain {
								pillBadge(p, "Primary", p.TextSecondary, p.BgControl)
							}
						})
						ui.Text(w.Path).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
						if disableReason != "" && !isCurrent {
							ui.Text(disableReason).Style(s.FontSize(10.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
						}
					})
				})

				if !isCurrent {
					iconBtn(p, icTrash, 15, p.Danger, "Remove worktree "+bName, !canRemove, func() {
						st.SheetWorktreePath = w.Path
						st.SheetBranchName = bName
						st.OpenSheet(SheetRemoveWorktreeConfirm, state.Target)
					})
				}
			})
		}
	})
}

func smallActionBtn(p theme.Palette, text, label string, fg, bg s.Color, disabled bool, onClick func()) {
	ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).Style(
		s.MinHeight(34), s.Padding(0, 10), s.Radius(6), s.Background(bg),
		s.Align(s.Center), s.Justify(s.Center), s.Disabled(s.Opacity(0.38)), s.NoShrink(true),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
	})
}

func refsDetailPane(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	if state.Target.Key.Path == "" {
		renderNoRepoEmptyState(p, st, state, icBranch, "Select a repository to manage branches and stashes")
		return
	}
	writeOff := !state.CanWrite || state.Busy != ""
	selKind := st.SelectedRefKind.Get()
	selID := st.SelectedRefID.Get()

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.BgCanvas)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20), s.Gap(14)).Children(func() {
			repoName := state.Repo.Name
			if repoName == "" {
				repoName, _ = FileBaseAndDir(state.Target.Key.Path)
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				icBranch.at(20, p.Accent)
				ui.Text(repoName+" · Branches and Stashes").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			})
			infoRow(p, "Current Branch", state.Target.Branch)
			if state.Upstream != "" {
				infoRow(p, "Upstream", fmt.Sprintf("%s (↑%d ↓%d)", state.Upstream, state.Repo.Ahead, state.Repo.Behind))
			} else {
				infoRow(p, "Upstream", "No upstream")
			}
			stashSummary := fmt.Sprintf("%d saved", len(state.Stashes))
			if state.StashError != "" {
				stashSummary = "Unavailable"
			}
			infoRow(p, "Stashes", stashSummary)
			infoRow(p, "Worktrees", fmt.Sprintf("%d", len(state.Repo.Worktrees)))

			if selKind != "" && selID != "" {
				hairlineH(p)
				ui.Text("Selected").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
				infoRow(p, selKind, selID)
			}

			hairlineH(p)
			ui.Text("Quick Actions").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
				primaryBtn(p, "New Branch", writeOff, func() {
					hooks.selection()
					st.BranchNameInput.Set("")
					st.OpenSheet(SheetCreateBranch, state.Target)
				})
				secondaryBtn(p, "Stash Changes", writeOff || len(state.Changes) == 0, func() {
					hooks.selection()
					st.StashMessageInput.Set("")
					st.StashIncludeUntracked.Set(true)
					st.OpenSheet(SheetSaveStash, state.Target)
				})
				secondaryBtn(p, "New Worktree", writeOff, func() {
					hooks.selection()
					st.WTBranchInput.Set("")
					st.WTPathInput.Set("")
					st.WTNewBranch.Set(true)
					st.OpenSheet(SheetCreateWorktree, state.Target)
				})
				secondaryBtn(p, "Sync", false, func() {
					hooks.selection()
					st.OpenSheet(SheetSync, state.Target)
				})
			})
		})
	})
}
