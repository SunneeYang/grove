package views

import (
	"fmt"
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

func changesView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	if state.Target.Key.Path == "" {
		renderNoRepoEmptyState(p, st, state, icRepoFolder, "Select a repository to see changes")
		return
	}

	// Compact single summary bar (Repo + Branch + Sync already live in the unified 52dp top bar)
	totalAdds, totalDels := 0, 0
	for _, c := range state.Changes {
		a, d, _ := ChangeStats(c)
		totalAdds += a
		totalDels += d
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(38), s.Padding(0, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(fmt.Sprintf("Changed files · %d", len(state.Changes))).Style(
			s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true),
		)
		if len(state.Changes) > 0 {
			inlineDiffStats(p, totalAdds, totalDels, false, !unfolded)
		}
		ui.Box().Style(s.Grow(1))
	})

	// Conflict / In-Progress Operation Banner (Abort opens confirmation sheet!)
	if state.Operation.InProgress || state.Operation.HasConflicts {
		conflictBanner(p, st, state, act)
	}

	conflictFiles, unstagedFiles, stagedFiles := SplitDesktopChangesWithConflicts(state)
	totalConflicts := len(conflictFiles)
	totalStaged := len(stagedFiles)
	totalUnstaged := len(unstagedFiles)
	// Never enable working-tree Stage/Discard/Commit while a read-only history file is still clearing.
	writeDisabled := !state.CanWrite || state.Busy != "" || state.File.Commit != ""

	if state.Loading && len(state.Changes) == 0 {
		skeletonRows(p, 5)
	} else {
		ui.ScrollView().TrackScroll(st.ChangesScroll).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
			Children(func() {
				if len(state.Changes) == 0 {
					desc := "No changes to commit."
					if state.Repo.Ahead > 0 {
						desc = fmt.Sprintf("Unpushed commits · %d", state.Repo.Ahead)
					}
					emptyState(p, icCheck, "Working tree clean", desc)
					ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Gap(8), s.Justify(s.Center), s.Wrap(true)).Children(func() {
						secondaryBtn(p, "View sync status", false, func() {
							st.OpenSheet(SheetSync, state.Target)
						})
						if state.CanAmend {
							secondaryBtn(p, "Amend Last Commit", writeDisabled, func() {
								openAmendCommit(st, state, unfolded)
							})
						} else if state.Target.Head != "" {
							ui.Text(amendDisabledReason(state)).Style(s.FontSize(12), s.TextColor(p.TextMuted))
						}
					})
					return
				}

				// Dedicated Conflicts section above Unstaged so Unstaged & Stage All (M) only count/stage non-conflicted files!
				if totalConflicts > 0 {
					sectionBar(p, "Conflicts", totalConflicts, nil)
					for _, c := range conflictFiles {
						renderChangeRow(p, st, state, act, hooks, c, false, unfolded)
					}
				}

				// Match the desktop order: unstaged above staged.
				// Section header counts ALWAYS match bulk action button counts!
				if len(unstagedFiles) > 0 {
					sectionBar(p, "Unstaged", totalUnstaged, func() {
						bulkActionBtn(p, fmt.Sprintf("Stage All (%d)", totalUnstaged), writeDisabled || totalUnstaged == 0, func() {
							hooks.light()
							if act.StageAll != nil {
								act.StageAll(state.Target, false)
							}
						})
					})
					for _, c := range unstagedFiles {
						renderChangeRow(p, st, state, act, hooks, c, false, unfolded)
					}
				}

				if len(stagedFiles) > 0 {
					sectionBar(p, "Staged", totalStaged, func() {
						bulkActionBtn(p, fmt.Sprintf("Unstage All (%d)", totalStaged), writeDisabled, func() {
							hooks.light()
							if act.StageAll != nil {
								act.StageAll(state.Target, true)
							}
						})
					})
					for _, c := range stagedFiles {
						renderChangeRow(p, st, state, act, hooks, c, true, unfolded)
					}
				}
			})
	}

	// Compact sticky bottom commit bar (hidden on clean worktree; Unfolded uses right-pane inline Commit Dock).
	if !unfolded && len(state.Changes) > 0 {
		canOpenCommit := !writeDisabled && !state.Operation.InProgress && !state.Operation.HasConflicts && (totalStaged > 0 || state.CanAmend)
		ui.Row().Label("Commit bar").Style(
			s.Width(s.Fill), s.MinHeight(60), s.Padding(8, 14), s.Gap(10),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
			s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
				icCommit.at(18, p.Accent)
				statusLabel := fmt.Sprintf("Staged files · %d", totalStaged)
				if totalStaged == 0 && state.CanAmend {
					statusLabel = "Nothing staged · Amend available"
				}
				ui.Text(statusLabel).Style(
					s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			ui.Dynamic(func() {
				draft := st.DraftFor(state.Target.Key)
				commitBtnLabel := "Commit…"
				if totalStaged == 0 && state.CanAmend {
					commitBtnLabel = "Amend…"
				} else if strings.TrimSpace(draft) != "" {
					commitBtnLabel = "Resume Editing"
				}
				primaryBtn(p, commitBtnLabel, !canOpenCommit, func() {
					if totalStaged == 0 && state.CanAmend {
						openAmendCommit(st, state, false)
						return
					}
					st.OpenSheet(SheetCommit, state.Target)
				})
			})
		})
	}
}

func openAmendCommit(st *UIState, state mobile.State, unfolded bool) {
	if !state.CanAmend {
		return
	}
	st.CommitPush.Set(false)
	prefillHeadMessageIfBlank(st, state, state.Target.Key)
	if unfolded {
		st.CommitAmend.Set(true)
		st.InlineCommitExpanded.Set(true)
		return
	}
	st.OpenSheet(SheetCommit, state.Target)
	st.CommitAmend.Set(true)
}

// prefillHeadMessageIfBlank prefills ONLY verified state.HeadMessage (never falls back to Graph[0]).
func prefillHeadMessageIfBlank(st *UIState, state mobile.State, key app.RepoKey) {
	if strings.TrimSpace(st.DraftText.Peek()) != "" {
		return
	}
	if msg := strings.TrimSpace(state.HeadMessage); msg != "" {
		st.SaveDraft(key, msg)
	}
}

func bulkActionBtn(p theme.Palette, label string, disabled bool, onClick func()) {
	ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center),
			s.NoShrink(true), s.Disabled(s.Opacity(0.38)),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Accent), s.SingleLine(true))
		})
}

func renderChangeRow(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, c mobile.Change, inStagedSection, compactMaster bool) {
	base, dir := FileBaseAndDir(c.Path)
	partial := c.Staged != nil && c.Unstaged != nil
	selected := state.File.Commit == "" && state.File.Path == c.Path && state.File.Staged == inStagedSection

	var fc *model.FileChange
	if inStagedSection {
		fc = c.Staged
	} else {
		fc = c.Unstaged
	}
	isConflicted := !inStagedSection && isConflictedChangeItem(c)
	adds, dels, isBin := 0, 0, false
	stChar := "M"
	stCol := p.Modified
	var badgeWidth float32 = 14
	if fc != nil {
		adds, dels, isBin = fc.Additions, fc.Deletions, fc.IsBinary
		if isConflicted {
			code := mobileConflictCode(c, nil)
			if isBin {
				stChar = "BN"
			} else if code != "" {
				stChar = code
			} else {
				stChar = "U"
			}
			stCol = mobileConflictCodeColor(p, code, isBin)
			badgeWidth = 22
		} else {
			if fc.Status == "?" || fc.Status == "??" {
				stChar = "?"
			} else if len(fc.Status) > 0 {
				stChar = fc.Status[:1]
			}
			stCol = statusTypeColor(p, stChar)
		}
	}

	rowH := float32(58)
	if compactMaster {
		rowH = 52
	}
	bg := p.BgPane
	if selected {
		bg = p.AccentSubtle
	}

	rowLabel := "View diff " + c.Path
	menuLabel := "File actions for " + c.Path
	if partial && inStagedSection {
		rowLabel = "View staged diff " + c.Path
		menuLabel = "Staged file actions for " + c.Path
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(rowH), s.Padding(0, 4, 0, 0), s.Align(s.Center),
		s.NoShrink(true), s.Background(bg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		if selected {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
		}
		ui.ButtonBase().Label(rowLabel).AccessSelected(selected).OnClick(func() {
			hooks.selection()
			if act.ShowFile != nil {
				file := mobile.File{Path: c.Path, Staged: inStagedSection}
				act.ShowFile(state.Target, file, fileOptionsForTarget(st, state.File, file, state.Options))
			}
		}).Style(
			s.Grow(1), s.MinWidth(0), s.MinHeight(rowH), s.Padding(6, 4, 6, 10), s.Gap(8),
			s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		).Children(func() {
			ui.Text(stChar).Style(
				s.Width(badgeWidth), s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Bold),
				s.TextColor(stCol), s.NoShrink(true),
			)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				nameCol := p.TextPrimary
				if selected {
					nameCol = p.Accent
				}
				ui.Row().Style(s.Gap(5), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					ui.Text(base).Style(
						s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(nameCol),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
					if partial && !compactMaster {
						pillBadge(p, "Partial", p.Accent, p.AccentSubtle)
					}
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0)).Children(func() {
					ui.Text(dir).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
					if compactMaster && !partial {
						inlineDiffStats(p, adds, dels, isBin, false)
					}
				})
				if partial && compactMaster {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						pillBadge(p, "Partial", p.Accent, p.AccentSubtle)
						inlineDiffStats(p, adds, dels, isBin, false)
					})
				}
			})
			if !compactMaster {
				inlineDiffStats(p, adds, dels, isBin, false)
			}
		})

		// Visible … action menu button (Stage / Unstage / Discard including untracked)
		iconBtn(p, icMore, 16, p.TextMuted, menuLabel, false, func() {
			hooks.selection()
			st.SheetFilePath = c.Path
			st.OpenSheet(SheetFileMenu, state.Target)
		})

		// Trailing 44dp stage / unstage / resolve-sheet button (NEVER 1-tap blind resolve on conflicts!)
		actionLabel := "Stage " + base
		if isConflicted {
			actionLabel = "Resolve " + base
		} else if inStagedSection {
			actionLabel = "Unstage " + base
		} else if partial {
			actionLabel = "Stage remaining changes in " + base
		}
		disabled := !state.CanWrite || state.Busy != "" || state.File.Commit != "" || (isConflicted && act.ResolveConflict == nil)
		ui.ButtonBase().Label(actionLabel).Disabled(disabled).OnClick(func() {
			hooks.light()
			if isConflicted {
				st.SheetFilePath = c.Path
				st.OpenSheet(SheetFileMenu, state.Target)
				return
			}
			if act.Stage != nil {
				act.Stage(state.Target, c.Path, inStagedSection)
			}
		}).Style(
			s.Width(MinTouchTarget), s.Height(MinTouchTarget), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Disabled(s.Opacity(0.38)),
		).Children(func() {
			boxBg, boxBorder, icCol := s.Transparent, p.BorderStrong, p.TextSecondary
			ic := icPlus
			if isConflicted {
				boxBg, boxBorder, icCol, ic = p.BannerWarnBg, p.BannerWarnBorder, p.Modified, icWarn
			} else if inStagedSection {
				boxBg, boxBorder, icCol, ic = p.AccentSubtle, s.Transparent, p.Accent, icCheck
			}
			ui.Box().Style(
				s.Width(28), s.Height(28), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				s.Background(boxBg), s.BorderWidth(1), s.BorderColor(boxBorder),
			).Children(func() {
				ic.at(15, icCol)
			})
		})
	})
}

func conflictBanner(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	op := state.Operation
	opName := "Git operation"
	switch op.Kind {
	case model.OpMerge:
		opName = "Merge"
	case model.OpRebase:
		opName = "Rebase"
	case model.OpCherryPick:
		opName = "Cherry-pick"
	case model.OpRevert:
		opName = "Revert"
	}
	isReady := op.InProgress && !op.HasConflicts && len(op.ConflictFiles) == 0
	var msg string
	if !op.InProgress {
		msg = "Unresolved conflicts"
		if n := len(op.ConflictFiles); n > 0 {
			msg = fmt.Sprintf("Unresolved conflicts · %d", n)
		}
	} else {
		msg = opName + " in progress"
		if n := len(op.ConflictFiles); n > 0 {
			msg = fmt.Sprintf("%s · %d unresolved", opName, n)
		} else if isReady {
			msg = opName + " · Ready to continue"
		}
		if op.CurrentSHA != "" {
			commitPart := op.CurrentSHA
			if op.CurrentSubject != "" {
				commitPart += " " + op.CurrentSubject
			}
			msg += " · " + commitPart
		}
	}
	disabled := !state.CanWrite || state.Busy != "" || state.File.Commit != ""
	canSkip := op.InProgress && (op.Kind == model.OpRebase || op.Kind == model.OpCherryPick || op.Kind == model.OpRevert)

	bannerBg, bannerBorder, bannerFg, bannerIc, bannerIcCol := p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText, icWarn, p.Modified
	if isReady {
		bannerBg, bannerBorder, bannerFg, bannerIc, bannerIcCol = p.AddedBg, p.Added, p.Added, icCheck, p.Added
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 12), s.Gap(8), s.Wrap(true),
		s.Align(s.Center), s.NoShrink(true),
		s.Background(bannerBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(bannerBorder),
	).Children(func() {
		bannerIc.at(16, bannerIcCol)
		ui.Text(msg).Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(bannerFg), s.MaxLines(2), s.Ellipsis("…"),
		)
		if !op.InProgress {
			return
		}
		continueBg, continueFg := p.BgControl, p.TextMuted
		if isReady {
			continueBg, continueFg = p.Accent, p.AccentText
		}
		ui.ButtonBase().Label("Continue operation").Disabled(disabled || op.HasConflicts).OnClick(func() {
			if act.Continue != nil {
				act.Continue(state.Target)
			}
		}).Style(
			s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(continueBg), s.Disabled(s.Opacity(0.45)),
		).Children(func() {
			ui.Text("Continue").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(continueFg))
		})
		if canSkip {
			// Safety confirmation: Skip MUST open SheetSkipConfirm rather than executing on 1 tap!
			ui.ButtonBase().Label("Skip operation").Disabled(disabled || act.Skip == nil).OnClick(func() {
				st.SheetOpKind = op.Kind
				st.SheetOpSHA = op.CurrentSHA
				st.OpenSheet(SheetSkipConfirm, state.Target)
			}).Style(
				s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
				s.Background(p.BgControl), s.Disabled(s.Opacity(0.4)),
			).Children(func() {
				ui.Text("Skip…").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
			})
		}
		// Safety confirmation: Abort MUST open SheetAbortConfirm rather than executing on 1 tap!
		ui.ButtonBase().Label("Abort operation").Disabled(disabled).OnClick(func() {
			st.SheetOpKind = op.Kind
			st.SheetOpSHA = op.CurrentSHA
			st.OpenSheet(SheetAbortConfirm, state.Target)
		}).Style(
			s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.DangerBg), s.Disabled(s.Opacity(0.4)),
		).Children(func() {
			ui.Text("Abort…").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Danger))
		})
	})
}

// renderInlineCommitDock mounts the collapsible Desktop-style Commit Dock at the bottom of the
// Unfolded TabChanges right pane. The TextArea stays outside read()-driven Dynamic so typing never drops focus.
func renderInlineCommitDock(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	ui.Watch(st.CommitAmend.Get, func(on, prev bool) {
		if on && !prev {
			// Explicitly clear CommitPush whenever Amend is enabled (never merely mask it!).
			if st.CommitPush.Peek() {
				st.CommitPush.Set(false)
			}
			cur := ui.Untrack(read)
			if cur.Target.Key.Path != "" {
				prefillHeadMessageIfBlank(st, cur, cur.Target.Key)
			}
		}
	})

	ui.Show(st.HasTarget.Get, func() {
		ui.Column().Label("Commit bar").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Background(p.BgPane),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong),
		).Children(func() {
			// Collapsible header bar
			ui.Dynamic(func() {
				state := read()
				expanded := st.InlineCommitExpanded.Get()
				stagedCount := CountStagedFiles(state.Changes)
				ui.Row().Style(
					s.Width(s.Fill), s.MinHeight(42), s.Padding(4, 12), s.Gap(8),
					s.Align(s.Center), s.Background(p.BgSidebar),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					icCommit.at(16, p.Accent)
					title := fmt.Sprintf("Staged files · %d", stagedCount)
					if len(state.Changes) == 0 {
						title = "Working tree clean"
					}
					ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
					if st.CommitAmend.Get() {
						pillBadge(p, "Amend", p.Modified, p.BannerWarnBg)
					}
					ui.Box().Style(s.Grow(1))
					toggleLabel := "Collapse commit bar"
					chev := icDownChevron
					if !expanded {
						toggleLabel = "Expand commit bar"
						chev = icUpChevron
					}
					ui.ButtonBase().Label(toggleLabel).OnClick(func() {
						hooks.selection()
						st.InlineCommitExpanded.Set(!expanded)
					}).Style(
						s.MinHeight(34), s.Padding(0, 8), s.Gap(4), s.Radius(6),
						s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(p.BgHover)),
					).Children(func() {
						ui.Text(toggleLabel).Style(s.FontSize(11.5), s.TextColor(p.TextSecondary), s.SingleLine(true))
						chev.at(12, p.TextMuted)
					})
				})
			})

			// Expanded body with stable TextArea
			ui.Show(st.InlineCommitExpanded.Get, func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(8)).Children(func() {
					// Inline error banner
					ui.Dynamic(func() {
						if errMsg := read().Error; errMsg != "" {
							ui.Row().Style(
								s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(6),
								s.Align(s.Center), s.Background(p.DangerBg),
							).Children(func() {
								icWarn.at(14, p.Danger)
								ui.Text(errMsg).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Danger))
							})
						}
					})

					// Stable commit editor (mounted once; never rebuilt by snapshots or keystrokes!)
					ui.TextArea(st.DraftText).Placeholder("Commit summary, then a blank line and optional details…").OnChange(func() {
						cur := ui.Untrack(read)
						if cur.Target.Key.Path != "" {
							st.SaveDraft(cur.Target.Key, st.DraftText.Peek())
						}
					}).Label("Commit message").Style(
						s.Width(s.Fill), s.MinHeight(64), s.MaxHeight(104), s.Padding(8, 10), s.Radius(8),
						s.Background(p.BgInput), s.FontSize(13), s.TextColor(p.TextPrimary),
					)

					// Controls & submit row
					ui.Dynamic(func() {
						state := read()
						mismatched, _, _ := st.TargetMismatch(state)
						target := state.Target
						h := ActiveHost(state)
						hostName := HostDisplayName(h)
						stagedCount := CountStagedFiles(state.Changes)
						draft := st.DraftText.Get()
						firstLine := draft
						if nl := strings.IndexByte(draft, '\n'); nl >= 0 {
							firstLine = draft[:nl]
						}
						firstLen := utf8.RuneCountInString(firstLine)
						transientBusy := state.Busy != "" || state.Loading
						amendDisabled := transientBusy || !state.CanAmend
						amend := st.CommitAmend.Get() && (state.CanAmend || transientBusy)
						isNewBranch := state.Upstream == ""
						pushDisabled := transientBusy || !state.CanPush || state.Repo.Behind > 0 || amend
						pushOn := st.CommitPush.Get() && !pushDisabled
						trimmed := strings.TrimSpace(draft)
						canSubmit := !mismatched && state.CanWrite && state.Busy == "" && state.File.Commit == "" &&
							target.Key.Path != "" && trimmed != "" &&
							(stagedCount > 0 || amend) && (!pushOn || (state.CanPush && state.Repo.Behind == 0))

						if amend && state.HeadMessageError != "" {
							ui.Row().Style(
								s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Radius(6),
								s.Align(s.Center), s.Background(p.BannerWarnBg),
							).Children(func() {
								icWarn.at(14, p.Modified)
								ui.Text(state.HeadMessageError).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.BannerWarnText))
								smallActionBtn(p, "Retry", "Retry loading the last commit message", p.Accent, p.AccentSubtle, state.Loading || state.Busy != "" || act.RefreshHeadMessage == nil, func() {
									act.RefreshHeadMessage(target)
								})
							})
						} else if !state.CanAmend && stagedCount == 0 {
							ui.Text(amendDisabledReason(state)).Style(s.FontSize(11.5), s.TextColor(p.TextMuted))
						}
						if !state.CanPush && state.PushDisabledReason != "" {
							ui.Text(state.PushDisabledReason).Style(s.FontSize(11.5), s.TextColor(p.TextMuted))
						}

						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text("Amend").Style(s.FontSize(12), s.TextColor(func() s.Color {
									if amendDisabled {
										return p.TextMuted
									}
									return p.TextSecondary
								}))
								ui.Box().Disabled(amendDisabled).Style(s.Disabled(s.Opacity(0.4))).Children(func() {
									mobileui.Switch(st.CommitAmend, "Amend Last Commit")
								})
							})
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								lbl := "Commit and Push"
								if isNewBranch && state.CanPush {
									lbl = "Publish Branch"
								}
								ui.Text(lbl).Style(s.FontSize(12), s.TextColor(func() s.Color {
									if pushDisabled {
										return p.TextMuted
									}
									return p.TextSecondary
								}))
								ui.Box().Disabled(pushDisabled).Style(s.Disabled(s.Opacity(0.4))).Children(func() {
									mobileui.Switch(st.CommitPush, "Push after committing")
								})
							})
							ui.Text(fmt.Sprintf("%d/50", firstLen)).Style(
								s.Font(theme.FontMono), s.FontSize(11), s.FontFeatures("tnum"),
								s.TextColor(func() s.Color {
									if firstLen > 50 {
										return p.Modified
									}
									return p.TextMuted
								}),
							)
							ui.Box().Style(s.Grow(1))
							btnText := commitSubmitLabel(hostName, target.Branch, amend, pushOn, isNewBranch, state.Repo.Ahead)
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
							}).Style(s.MaxWidth(s.Fill))
						})
					})
				})
			})
		})
	})
}
