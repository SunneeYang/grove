package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func changesView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded, inDetailPane bool) {
	if state.Target.Key.Path == "" {
		emptyState(p, icRepoFolder, "选择仓库查看改动", "从仓库列表中点选目标电脑上的仓库或工作树。")
		return
	}

	host := ActiveHost(state)
	// Always stamp owning host attribution in Unfolded right Changes pane to prevent cross-host confusion.
	if inDetailPane && host != nil {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 14), s.Gap(8),
			s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			hostIcon(host.Meta.OS, host.Meta.Kind).at(15, p.HostRemote)
			ui.Text(HostDisplayName(host)).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.HostRemote), s.SingleLine(true))
			statusDot(p, host.Status)
			ui.Box().Style(s.Grow(1))
			ui.Text(HostStatusLabel(host)).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		if !HostIsOnline(host) {
			updated := ""
			if !state.Updated.IsZero() {
				updated = state.Updated.Format("15:04")
			}
			offlineBanner(p, host, updated, func() {
				if act.Reconnect != nil {
					act.Reconnect(host.Meta.ID)
				}
			})
		}
	}

	// Repo heading + branch selector
	repoName := state.Repo.Name
	if repoName == "" {
		repoName, _ = FileBaseAndDir(state.Target.Key.Path)
	}
	branchLabel := state.Target.Branch
	if branchLabel == "" {
		branchLabel = state.Repo.Branch
	}
	if branchLabel == "" {
		branchLabel = "HEAD"
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 14), s.Gap(8),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
	).Children(func() {
		titleSize := float32(21)
		if unfolded && !inDetailPane {
			titleSize = 18
		}
		ui.Text(repoName).Style(
			s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary),
			s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(52), s.Shrink(1),
		)
		maxBrW := float32(150)
		if unfolded && !inDetailPane {
			maxBrW = 104
		}
		ui.ButtonBase().Label("分支与工作树 "+branchLabel).OnClick(func() {
			st.OpenSheet(SheetBranches, state.Target)
		}).Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 4), s.Gap(4), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Radius(6),
			s.Hover(s.Background(p.BgHover)),
		).Children(func() {
			icBranch.at(14, p.TextSecondary)
			ui.Text(branchLabel).Style(
				s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary),
				s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(maxBrW),
			)
			icDownChevron.at(12, p.TextMuted)
		})
	})

	// Summary bar: file count + +/- stats + blocks + ahead/behind sync button
	totalAdds, totalDels := 0, 0
	for _, c := range state.Changes {
		a, d, _ := ChangeStats(c)
		totalAdds += a
		totalDels += d
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 10, 0, 14), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(fmt.Sprintf("%d 个文件", len(state.Changes))).Style(
			s.FontSize(12.5), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true),
		)
		inlineDiffStats(p, totalAdds, totalDels, false, !unfolded || inDetailPane)
		ui.Box().Style(s.Grow(1))
		ui.ButtonBase().Label("查看同步状态").OnClick(func() {
			st.OpenSheet(SheetSync, state.Target)
		}).Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.NoShrink(true), s.Radius(6),
			s.Hover(s.Background(p.BgHover)),
		).Children(func() {
			icPush.at(12, p.TextSecondary)
			ui.Text(fmt.Sprintf("%d", state.Repo.Ahead)).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
			icPull.at(12, p.TextSecondary)
			ui.Text(fmt.Sprintf("%d", state.Repo.Behind)).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
		})
	})

	// Conflict / In-Progress Operation Banner (DESIGN_MOBILE.md §1.3)
	if state.Operation.InProgress || state.Operation.HasConflicts {
		conflictBanner(p, state, act)
	}

	stagedOnly, partial, unstagedOnly := PartitionChanges(state.Changes)
	totalStaged := CountStagedFiles(state.Changes)
	totalUnstaged := CountUnstagedFiles(state.Changes)
	writeDisabled := !state.CanWrite || state.Busy != ""

	if state.Loading && len(state.Changes) == 0 {
		skeletonRows(p, 5)
	} else {
		ui.ScrollView().TrackScroll(st.ChangesScroll).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
			Children(func() {
				if len(state.Changes) == 0 {
					desc := "没有待提交的改动。"
					if state.Repo.Ahead > 0 {
						desc = fmt.Sprintf("还有 %d 个提交尚未推送到远端。", state.Repo.Ahead)
					}
					emptyState(p, icCheck, "工作区干净", desc)
					ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center)).Children(func() {
						secondaryBtn(p, "查看同步状态", false, func() {
							st.OpenSheet(SheetSync, state.Target)
						})
					})
					return
				}

				if len(stagedOnly) > 0 {
					sectionBar(p, "已暂存", len(stagedOnly), func() {
						bulkActionBtn(p, fmt.Sprintf("全部取消 (%d)", totalStaged), writeDisabled || totalStaged == 0, func() {
							hooks.light()
							if act.StageAll != nil {
								act.StageAll(state.Target, true)
							}
						})
					})
					for _, c := range stagedOnly {
						renderChangeRow(p, st, state, act, hooks, c, unfolded && !inDetailPane, inDetailPane)
					}
				}

				if len(partial) > 0 {
					needUnstageAll := len(stagedOnly) == 0 && totalStaged > 0
					needStageAll := len(unstagedOnly) == 0 && totalUnstaged > 0
					var partialRight func()
					if needUnstageAll || needStageAll {
						partialRight = func() {
							ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								if needStageAll {
									bulkActionBtn(p, fmt.Sprintf("全部暂存 (%d)", totalUnstaged), writeDisabled, func() {
										hooks.light()
										if act.StageAll != nil {
											act.StageAll(state.Target, false)
										}
									})
								}
								if needUnstageAll {
									bulkActionBtn(p, fmt.Sprintf("全部取消 (%d)", totalStaged), writeDisabled, func() {
										hooks.light()
										if act.StageAll != nil {
											act.StageAll(state.Target, true)
										}
									})
								}
							})
						}
					}
					sectionBar(p, "部分暂存", len(partial), partialRight)
					for _, c := range partial {
						renderChangeRow(p, st, state, act, hooks, c, unfolded && !inDetailPane, inDetailPane)
					}
				}

				if len(unstagedOnly) > 0 {
					sectionBar(p, "未暂存", len(unstagedOnly), func() {
						bulkActionBtn(p, fmt.Sprintf("全部暂存 (%d)", totalUnstaged), writeDisabled || totalUnstaged == 0, func() {
							hooks.light()
							if act.StageAll != nil {
								act.StageAll(state.Target, false)
							}
						})
					})
					for _, c := range unstagedOnly {
						renderChangeRow(p, st, state, act, hooks, c, unfolded && !inDetailPane, inDetailPane)
					}
				}
			})
	}

	// Unified sticky single-line commit dock (read DraftFor inside local Dynamic so typing never rebuilds changesView)
	ui.Row().Label("提交底栏").Style(
		s.Width(s.Fill), s.MinHeight(60), s.Padding(8, 14), s.Gap(10),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
			icCommit.at(18, p.Accent)
			ui.Text(fmt.Sprintf("已暂存 %d 个文件", totalStaged)).Style(
				s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary),
				s.SingleLine(true), s.Ellipsis("…"),
			)
		})
		ui.Dynamic(func() {
			draft := st.DraftFor(state.Target.Key)
			commitBtnLabel := "提交…"
			if strings.TrimSpace(draft) != "" {
				commitBtnLabel = "继续编辑"
			}
			primaryBtn(p, commitBtnLabel, writeDisabled || totalStaged == 0, func() {
				st.OpenSheet(SheetCommit, state.Target)
			})
		})
	})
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

func renderChangeRow(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, c mobile.Change, compactMaster, inDetailPane bool) {
	base, dir := FileBaseAndDir(c.Path)
	adds, dels, isBin := ChangeStats(c)
	allStaged := c.Staged != nil && c.Unstaged == nil
	partial := c.Staged != nil && c.Unstaged != nil
	selected := state.File.Commit == "" && state.File.Path == c.Path

	rowH := float32(60)
	if compactMaster {
		rowH = 52
	}
	bg := p.BgPane
	if selected {
		bg = p.AccentSubtle
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(rowH), s.Padding(0, 6, 0, 0), s.Align(s.Center),
		s.NoShrink(true), s.Background(bg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		if selected {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
		}
		// Tap file content area to open Diff
		ui.ButtonBase().Label("查看差异 "+c.Path).AccessSelected(selected).OnClick(func() {
			hooks.selection()
			if act.ShowFile != nil {
				// Open unstaged diff by default when unstaged hunks exist; staged diff when fully staged.
				file := mobile.File{Path: c.Path, Staged: allStaged}
				act.ShowFile(state.Target, file, fileOptionsForTarget(st, state.File, file, state.Options))
			}
			// From Unfolded Repos right-side Changes pane, opening a file enters Changes + Diff split review!
			if inDetailPane {
				st.Tab.Set(TabChanges)
			}
		}).Style(
			s.Grow(1), s.MinWidth(0), s.MinHeight(rowH), s.Padding(6, 6, 6, 12), s.Gap(10),
			s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		).Children(func() {
			stChar := ChangeStatusChar(c)
			ui.Text(stChar).Style(
				s.Width(14), s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Bold),
				s.TextColor(statusTypeColor(p, stChar)), s.NoShrink(true),
			)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				nameCol := p.TextPrimary
				if selected {
					nameCol = p.Accent
				}
				ui.Text(base).Style(
					s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(nameCol),
					s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0)).Children(func() {
					if partial {
						subText := "部分暂存"
						if c.StagedHunks >= 0 && c.UnstagedHunks >= 0 {
							subText = fmt.Sprintf("已暂存 %d/%d 段", c.StagedHunks, c.StagedHunks+c.UnstagedHunks)
						}
						ui.Text(subText).Style(
							s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.Accent),
							s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
						)
					} else {
						ui.Text(dir).Style(
							s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
							s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
						)
					}
					// In Unfolded master pane, stats sit inline on the path row (DESIGN_MOBILE.md §4.3).
					if compactMaster {
						inlineDiffStats(p, adds, dels, isBin, false)
					}
				})
			})
			if !compactMaster {
				inlineDiffStats(p, adds, dels, isBin, false)
			}
		})

		// Trailing 44dp stage/unstage toggle button
		actionLabel := "暂存 " + base
		if allStaged {
			actionLabel = "取消暂存 " + base
		} else if partial {
			actionLabel = "暂存其余改动 " + base
		}
		disabled := !state.CanWrite || state.Busy != ""
		ui.ButtonBase().Label(actionLabel).Disabled(disabled).OnClick(func() {
			hooks.light()
			if act.Stage != nil {
				act.Stage(state.Target, c.Path, allStaged)
			}
		}).Style(
			s.Width(MinTouchTarget), s.Height(MinTouchTarget), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Disabled(s.Opacity(0.38)),
		).Children(func() {
			boxBg, boxBorder, icCol := s.Transparent, p.BorderStrong, p.TextSecondary
			ic := icPlus
			if allStaged {
				boxBg, boxBorder, icCol, ic = p.AccentSubtle, s.Transparent, p.Accent, icCheck
			} else if partial {
				boxBg, boxBorder, icCol, ic = p.AccentSubtle, s.Transparent, p.Accent, icPlus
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

func conflictBanner(p theme.Palette, state mobile.State, act mobile.Actions) {
	opName := "Git 操作"
	switch state.Operation.Kind {
	case model.OpMerge:
		opName = "合并 (Merge)"
	case model.OpRebase:
		opName = "变基 (Rebase)"
	case model.OpCherryPick:
		opName = "遴选 (Cherry-Pick)"
	case model.OpRevert:
		opName = "回滚 (Revert)"
	}
	msg := opName + "进行中"
	if n := len(state.Operation.ConflictFiles); n > 0 {
		msg = fmt.Sprintf("%s存在 %d 个冲突文件", opName, n)
	}
	disabled := !state.CanWrite || state.Busy != ""

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true),
		s.Background(p.BannerWarnBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BannerWarnBorder),
	).Children(func() {
		icWarn.at(16, p.Modified)
		ui.Text(msg).Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(p.BannerWarnText), s.SingleLine(true), s.Ellipsis("…"),
		)
		ui.ButtonBase().Label("继续操作").Disabled(disabled || state.Operation.HasConflicts).OnClick(func() {
			if act.Continue != nil {
				act.Continue(state.Target)
			}
		}).Style(
			s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.AccentSubtle), s.Disabled(s.Opacity(0.4)),
		).Children(func() {
			ui.Text("继续").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Accent))
		})
		ui.ButtonBase().Label("中止操作").Disabled(disabled).OnClick(func() {
			if act.Abort != nil {
				act.Abort(state.Target)
			}
		}).Style(
			s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.DangerBg), s.Disabled(s.Opacity(0.4)),
		).Children(func() {
			ui.Text("中止").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Danger))
		})
	})
}
