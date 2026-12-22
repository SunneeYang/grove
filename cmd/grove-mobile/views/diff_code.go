package views

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// fileOptionsForTarget adapts persisted view options for opening next, resetting
// per-file Force, PixelDiff, and table overrides when navigating to a different file or commit.
func fileOptionsForTarget(st *UIState, current, next mobile.File, base mobile.Options) mobile.Options {
	opts := fileOptionsFor(st, base)
	if current.Path != next.Path || current.Commit != next.Commit {
		opts.Force = false
		opts.PixelDiff = false
		opts.Format = ""
		opts.Keys = nil
		opts.AlignByRow = false
	}
	return opts
}

func diffPaneView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded, focus bool, canvasWidth float32) {
	readonly := state.File.Commit != ""
	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0),
		s.Background(p.BgCanvas), s.Overflow(s.Clip),
	).Children(func() {
		// In Unfolded Focus Diff mode, show offline, busy, and error banners above file header.
		if unfolded && focus {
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
			renderBusyAndErrorBanners(p, st, state, act)
		}

		// Never render a history commit file inside TabChanges while clear is in flight.
		if state.File.Path == "" || (readonly && st.Tab.Peek() == TabChanges) {
			emptyState(p, icFile, "No changes to review", "Choose a file in Changes or open a commit in History.")
			return
		}

		diff := state.Diff
		isImage := diff != nil && diff.Kind == model.DiffKindImage && diff.Image != nil
		isTable := diff != nil && diff.Kind == model.DiffKindTable && diff.Table != nil
		splitAllowed := CanSideBySide(canvasWidth)
		splitActive := splitAllowed && st.SplitMode.Get()
		tableActive := isTable && !st.TableRaw.Get()

		isConflicted := !readonly && IsConflictedChange(state, state.File.Path)

		// Sticky file header
		renderDiffFileHeader(p, st, state, act, hooks, diff, readonly, unfolded, focus, isImage, isTable, tableActive, splitAllowed, splitActive)

		if state.LoadingDiff && diff == nil {
			skeletonRows(p, 7)
		} else if isConflicted {
			renderMobileConflictView(p, st, state, hooks, diff)
		} else if diff == nil {
			emptyState(p, icFile, "Empty diff", "No changes to show for this file.")
		} else if oldPtr, newPtr, isLFS := lfs.ParseDiffPointers(*diff); isLFS {
			renderLFSPointerCard(p, state, act, diff, oldPtr, newPtr, readonly)
		} else if isImage {
			renderImageDiffView(p, st, state, act, hooks, diff)
		} else if tableActive {
			renderTableDiffView(p, st, state, act, hooks, diff)
		} else {
			renderCodeDiffView(p, st, state, act, hooks, diff, readonly, splitActive, canvasWidth)
		}

		// Bottom stepper dock:
		// - History file Diff (readonly): read-only < i/N > CommitFiles stepper dock
		// - Working-copy Diff (Compact or Unfolded Focus Diff): < i/N > + Stage + Commit(N) dock
		if readonly {
			renderHistoryDiffBottomDock(p, st, state, act, hooks)
		} else if !unfolded || focus {
			renderDiffBottomDock(p, st, state, act, hooks)
		}
	})
}

func renderDiffFileHeader(
	p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks,
	diff *model.FileDiff, readonly, unfolded, focus, isImage, isTable, tableActive, splitAllowed, splitActive bool,
) {
	base, _ := FileBaseAndDir(state.File.Path)
	repoName := state.Repo.Name
	if repoName == "" {
		repoName, _ = FileBaseAndDir(state.Target.Key.Path)
	}
	branch := state.Target.Branch
	if branch == "" {
		branch = state.Repo.Branch
	}

	adds, dels := 0, 0
	if diff != nil {
		adds, dels = app.CountDiffStats(diff)
	}
	change, _, hasChange := ChangeByPath(state.Changes, state.File.Path)
	isPartial := !readonly && hasChange && change.Staged != nil && change.Unstaged != nil

	headH := float32(60)
	if unfolded {
		headH = 52
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(headH), s.Padding(4, 8, 4, 12), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgCanvas),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		// In Unfolded Focus mode, context capsule moves into file header.
		if unfolded && focus {
			repoContextCapsule(p, ActiveHost(state), repoName, branch, len(state.Hosts) > 0, func() {
				st.DrawerOpen.Set(true)
			})
		}
		// In Unfolded History Diff, keep explicit back-to-commit button.
		if readonly && unfolded {
			iconBtn(p, icBackChevron, 18, p.TextSecondary, "Back to commit", false, func() {
				if act.ShowFile != nil {
					act.ShowFile(state.Target, mobile.File{}, state.Options)
				}
			})
		}

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(base).Style(
				s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary),
				s.SingleLine(true), s.Ellipsis("…"),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				if readonly {
					pillBadge(p, "Read-only", p.Accent, p.AccentSubtle)
					ui.Text(ShortSHA(state.File.Commit)).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true),
					)
				} else {
					sub := repoName + " · " + branch
					if ah := ActiveHost(state); ah != nil {
						sub = HostDisplayName(ah) + " · " + sub
					}
					ui.Text(sub).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
					if isPartial {
						// Proper >=36dp segmented touch target for switching staged/unstaged diff views.
						ui.Row().Style(
							s.Radius(7), s.Background(p.BgControl), s.Padding(2, 2), s.Gap(2), s.Align(s.Center), s.NoShrink(true),
						).Children(func() {
							seg := func(text string, targetStaged bool) {
								active := state.File.Staged == targetStaged
								lbl := text
								if !active {
									lbl = "Toggle staged view"
								}
								bg, fg := s.Transparent, p.TextSecondary
								if active {
									bg, fg = p.AccentSubtle, p.Accent
								}
								ui.ButtonBase().Label(lbl).AccessSelected(active).OnClick(func() {
									if active || act.ShowFile == nil {
										return
									}
									hooks.selection()
									next := state.File
									next.Staged = targetStaged
									act.ShowFile(state.Target, next, fileOptionsForTarget(st, state.File, next, state.Options))
								}).Style(
									s.MinHeight(36), s.Padding(0, 8), s.Radius(5),
									s.Align(s.Center), s.Justify(s.Center), s.Background(bg),
								).Children(func() {
									ui.Text(text).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
								})
							}
							seg("Unstaged", false)
							seg("Staged", true)
						})
					}
				}
			})
		})

		// Compact stats or image size delta
		if isImage && diff.Image != nil {
			var oldB, newB int64
			if diff.Image.Old != nil {
				oldB = diff.Image.Old.ByteSize
			}
			if diff.Image.New != nil {
				newB = diff.Image.New.ByteSize
			}
			delta := newB - oldB
			sign := "+"
			if delta < 0 {
				sign = "−"
				delta = -delta
			}
			ui.Text(sign+FormatBytes(delta)).Style(
				s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.NoShrink(true),
			)
		} else if diff != nil && !diff.IsBinary {
			inlineDiffStats(p, adds, dels, false, false)
		}

		// Lens mode toggle (images and conflicts render their own pill tabs!)
		if !readonly && IsConflictedChange(state, state.File.Path) {
			// Conflict view renders Summary | Ours | Theirs pill tabs below the file header.
		} else if isTable && len(diff.Hunks) > 0 {
			label := "Source"
			if !tableActive {
				label = "Table"
			}
			diffHeaderAction(p, label, func() {
				hooks.selection()
				st.TableRaw.Set(tableActive)
			})
		} else if !isImage && !tableActive && splitAllowed {
			label := "Split"
			if splitActive {
				label = "Unified"
			}
			diffHeaderAction(p, label, func() {
				hooks.selection()
				st.SplitMode.Set(!splitActive)
			})
		}

		// File more menu (workspace only; omitted in read-only history!)
		if !readonly {
			iconBtn(p, icMore, 18, p.TextSecondary, "File actions", false, func() {
				st.SheetFilePath = state.File.Path
				st.OpenSheet(SheetFileMenu, state.Target)
			})
		}

		// Unfolded focus mode toggle
		if unfolded {
			ic := icExpandCanvas
			lbl := "Full Width"
			if focus {
				ic = icCollapseCanvas
				lbl = "Show List"
			}
			iconBtn(p, ic, 18, p.TextSecondary, lbl, false, func() {
				hooks.light()
				st.FocusDiff.Set(!focus)
			})
		}
	})
}

func diffHeaderAction(p theme.Palette, label string, onClick func()) {
	ui.ButtonBase().Label(label).OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.MinWidth(MinTouchTarget), s.Padding(0, 8),
			s.Align(s.Center), s.Justify(s.Center), s.Radius(6), s.NoShrink(true),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.Accent), s.SingleLine(true))
		})
}

func renderLFSPointerCard(p theme.Palette, state mobile.State, act mobile.Actions, diff *model.FileDiff, oldPtr, newPtr *model.LFSPointer, readonly bool) {
	ptr := newPtr
	if ptr == nil {
		ptr = oldPtr
	}
	oid := "—"
	sizeStr := "—"
	if ptr != nil {
		oid = ptr.OID
		if len(oid) > 16 {
			oid = oid[:16] + "…"
		}
		sizeStr = FormatBytes(ptr.SizeBytes)
	}
	presLabel := "Unknown"
	presCol := p.TextMuted
	switch state.Presence {
	case lfs.PresencePointer:
		presLabel, presCol = "LFS pointer only on host", p.Modified
	case lfs.PresenceDownloaded:
		presLabel, presCol = "Downloaded on host", p.Added
	}

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(20, 16), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			pillBadge(p, "GIT LFS", p.Accent, p.AccentSubtle)
			ui.Text(presLabel).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(presCol))
		})
		hairlineH(p)
		infoRow(p, "Path", diff.Path)
		infoRow(p, "Object ID", oid)
		infoRow(p, "File size", sizeStr)
		if oldPtr != nil && newPtr != nil && oldPtr.SizeBytes != newPtr.SizeBytes {
			infoRow(p, "Size change", FormatBytes(oldPtr.SizeBytes)+" → "+FormatBytes(newPtr.SizeBytes))
		}
		if !readonly {
			disabled := !state.CanWrite || state.Busy != "" || state.Presence == lfs.PresenceDownloaded
			label := "Download LFS File on Host"
			if state.Presence == lfs.PresenceDownloaded {
				label = "LFS file ready on host"
			} else if state.Busy != "" {
				label = state.Busy
			}
			ui.Box().Style(s.Height(6))
			primaryBtn(p, label, disabled, func() {
				if act.LFSPull != nil {
					act.LFSPull(state.Target, diff.Path)
				}
			}).Style(s.Width(s.Fill))
		}
	})
}

func infoRow(p theme.Palette, k, v string) {
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(40), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(k).Style(s.FontSize(13), s.TextColor(p.TextSecondary), s.NoShrink(true))
		ui.Text(v).Style(
			s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextPrimary),
			s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
		)
	})
}

func renderCodeDiffView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, diff *model.FileDiff, readonly, split bool, canvasWidth float32) {
	if diff.IsBinary {
		emptyState(p, icFile, "Binary file", fmt.Sprintf("Size: %s. Text diff unavailable.", FormatBytes(diff.FileBytes)))
		return
	}
	if diff.TooLarge {
		emptyState(p, icWarn, "File too large to load automatically", fmt.Sprintf("Size: %s. Lines: %d.", FormatBytes(diff.FileBytes), diff.TotalLines))
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 20, 16), s.Justify(s.Center)).Children(func() {
			primaryBtn(p, "Load Diff Anyway", state.LoadingDiff, func() {
				if act.ShowFile != nil {
					opts := state.Options
					opts.Force = true
					act.ShowFile(state.Target, state.File, opts)
				}
			})
		})
		return
	}

	// AST / Semantic / Context / IgnoreWhitespace compact strip
	renderCodeControlBar(p, st, state, act, diff)

	// Semantic data view (JSON/YAML/TOML) when enabled
	if data := diff.SemanticData; data != nil && data.Error == "" && st.SemanticView.Get() {
		renderSemanticDataBody(p, data)
		return
	}

	// Structural notes & moved blocks panel
	if stt := diff.Structure; stt != nil && stt.Mode == "structural" {
		if stt.FormattingOnly {
			ui.Text("Formatting changes only. No syntax or logic changes detected.").Style(
				s.Width(s.Fill), s.Padding(6, 12), s.FontSize(12), s.TextColor(p.BannerWarnText), s.Background(p.BannerWarnBg), s.NoShrink(true),
			)
		} else if stt.CommentOnly {
			ui.Text("Comment changes only. No code changes detected.").Style(
				s.Width(s.Fill), s.Padding(6, 12), s.FontSize(12), s.TextColor(p.BannerWarnText), s.Background(p.BannerWarnBg), s.NoShrink(true),
			)
		}
		if len(stt.Moves) > 0 && st.MovesOpen.Get() {
			renderMovedBlocksStrip(p, stt.Moves)
		}
	}

	ctxLines := state.Options.ContextLines
	if ctxLines <= 0 {
		ctxLines = app.DefaultDiffContext
	}
	filters := app.DiffFilters{
		Formatting: st.HideFormatting.Get(),
		Comments:   st.HideComments.Get(),
	}
	expansions := st.GapExpansions.Get()
	layout := app.FlattenDiffRows(diff, split, filters, app.DiffContextState{Lines: ctxLines}, expansions)

	if len(layout.Rows) == 0 {
		if !readonly && IsConflictedChange(state, state.File.Path) {
			emptyState(p, icWarn, "Conflict with empty diff", "Use Accept Ours, Accept Theirs, or Mark Resolved above.")
			return
		}
		emptyState(p, icCheck, "No visible code changes", "Show formatting or comments, or expand the context.")
		return
	}

	fontSize := st.CodeFontSize.Get()
	lineH := max(18, fontSize+7.5)
	charW := fontSize * 0.62
	// Measure all mounted code lines once via ctx.Post so split panes share an exact
	// content width and neither overscroll nor drift apart on fallback fonts/emoji.
	measuredW := ui.NewSignal(float32(-1))
	var pendingW float32
	var flushQueued, disposed bool
	ctx := ui.Current()
	ui.OnCleanup(func() { disposed = true })
	onMeasure := func(w float32) {
		if cw := float32(math.Ceil(float64(w))); cw > pendingW {
			pendingW = cw
		}
		if !flushQueued && !disposed {
			flushQueued = true
			ctx.Post(func() {
				flushQueued = false
				if !disposed && measuredW.Peek() != pendingW {
					measuredW.Set(pendingW)
				}
			})
		}
	}
	codeW := func() float32 {
		if w := measuredW.Get(); w >= 0 {
			return w
		}
		return float32(layout.MaxChars) * charW
	}
	// Chrome in renderUnifiedLine: 16dp padding + 56dp line numbers + 20dp sign + 8dp slack.
	contentMinW := func() float32 {
		return max(canvasWidth, codeW()+100)
	}

	// Pinch gesture adjusts code font size smoothly between 10–18sp (DESIGN_MOBILE.md §3.3 & §5.3).
	wrap := ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
		OnPinch(func(ev ui.Pinch) {
			if ev.Scale <= 0 {
				return
			}
			next := max(MinCodeFontSize, min(MaxCodeFontSize, st.CodeFontSize.Peek()*ev.Scale))
			st.CodeFontSize.Set(next)
		})

	wrap.Children(func() {
		if split {
			paneFloor := max(0, (canvasWidth-1)/2)
			// Single-side chrome in renderSingleSplitCell: 14dp padding + 28dp line number + 16dp sign + 16dp slack.
			sideMinW := func() float32 {
				return max(paneFloor, codeW()+74)
			}
			renderSplitCodeRows(p, st, state, act, hooks, diff, layout, readonly, fontSize, lineH, paneFloor, sideMinW, onMeasure)
			return
		}
		renderUnifiedCodeRows(p, st, state, act, hooks, diff, layout, readonly, fontSize, lineH, contentMinW, onMeasure)
	})
}

func renderCodeControlBar(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, diff *model.FileDiff) {
	ctxLines := state.Options.ContextLines
	if ctxLines <= 0 {
		ctxLines = app.DefaultDiffContext
	}
	hasSem := diff.SemanticData != nil && diff.SemanticData.Error == ""
	hasAST := diff.Structure != nil && diff.Structure.Mode == "structural"

	ui.ScrollView().Style(
		s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Overflow(s.ScrollX),
		s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Row().Style(s.Height(40), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			if hasSem {
				semOn := st.SemanticView.Get()
				controlChip(p, "Text", !semOn, func() { st.SemanticView.Set(false) })
				controlChip(p, fmt.Sprintf("Semantic · %d", len(diff.SemanticData.Entries)), semOn, func() { st.SemanticView.Set(true) })
			}
			if hasAST {
				controlChip(p, "Hide Formatting", st.HideFormatting.Get(), func() { st.HideFormatting.Set(!st.HideFormatting.Peek()) })
				controlChip(p, "Hide Comments", st.HideComments.Get(), func() { st.HideComments.Set(!st.HideComments.Peek()) })
				if n := len(diff.Structure.Moves); n > 0 {
					controlChip(p, fmt.Sprintf("↕ %d moved", n), st.MovesOpen.Get(), func() { st.MovesOpen.Set(!st.MovesOpen.Peek()) })
				}
			}
			controlChip(p, "Ignore Whitespace", state.Options.IgnoreWhitespace, func() {
				if act.ShowFile != nil {
					opts := state.Options
					opts.IgnoreWhitespace = !opts.IgnoreWhitespace
					act.ShowFile(state.Target, state.File, opts)
				}
			})
			controlChip(p, fmt.Sprintf("Context · %d +", ctxLines), false, func() {
				if act.ShowFile != nil {
					opts := state.Options
					opts.ContextLines = app.NextContextLines(ctxLines)
					act.ShowFile(state.Target, state.File, opts)
				}
			})
			if ctxLines > app.DefaultDiffContext {
				controlChip(p, "Reset to 3 lines", false, func() {
					if act.ShowFile != nil {
						opts := state.Options
						opts.ContextLines = app.DefaultDiffContext
						act.ShowFile(state.Target, state.File, opts)
					}
				})
			}
		})
	})
}

func controlChip(p theme.Palette, label string, active bool, onClick func()) {
	bg, fg := p.BgControl, p.TextSecondary
	if active {
		bg, fg = p.AccentSubtle, p.Accent
	}
	ui.ButtonBase().Label(label).AccessSelected(active).OnClick(onClick).
		Style(
			s.Height(28), s.Padding(0, 9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(bg), s.NoShrink(true),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true))
		})
}

func renderMovedBlocksStrip(p theme.Palette, moves []model.MovedBlock) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.NoShrink(true),
		s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for _, m := range moves {
			kind := "Moved"
			col := p.Added
			if m.Modified {
				kind = "Moved and edited"
				col = p.Modified
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(fmt.Sprintf("↕ %s %s", m.Kind, m.Name)).Style(
					s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(11.5),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.Text(fmt.Sprintf("L%d–%d → L%d–%d", m.OldStart, m.OldEnd, m.NewStart, m.NewEnd)).Style(
					s.Font(theme.FontMono), s.FontSize(10.5), s.TextColor(p.TextMuted), s.NoShrink(true),
				)
				pillBadge(p, kind, col, col.Alpha(0.14))
			})
		}
	})
}

func renderSemanticDataBody(p theme.Palette, data *model.SemanticDataDiff) {
	if len(data.Entries) == 0 {
		emptyState(p, icCheck, "No semantic changes", "Only formatting or key order changed.")
		return
	}
	ui.List(data.Entries, func(e model.SemanticDataEntry) string { return e.Path }, func(e model.SemanticDataEntry, _ ui.ListRow) {
		mark, col := "~", p.Modified
		switch e.Status {
		case "A":
			mark, col = "+", p.Added
		case "D":
			mark, col = "−", p.Removed
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 12), s.Gap(8), s.Align(s.Center),
			s.Background(p.BgCanvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			pillBadge(p, mark, col, col.Alpha(0.14))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(e.Path).Style(s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				val := e.NewValue
				if e.OldValue != "" && e.NewValue != "" {
					val = e.OldValue + " → " + e.NewValue
				} else if e.OldValue != "" {
					val = e.OldValue
				}
				ui.Text(val).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	}).RowHeight(46).Overscan(8).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
}

// Keep vertical-dominant trackpad scrolls (including precise pure-vertical events so
// same-frame mixes share pendingY) on the outer vertical ScrollView, preventing inner
// ScrollX code blocks from consuming tiny DX and dropping DY.
func verticalDominantScrollHandler(scroll *ui.ScrollState) func(ui.ScrollEvent) bool {
	var hasPending bool
	var pendingY float32
	if scroll != nil {
		ui.Watch(scroll.Y, func(_, _ float32) { hasPending = false })
	}
	return func(ev ui.ScrollEvent) bool {
		if ev.Mods&ui.Shift != 0 || (ev.DX == 0 && !ev.Precise) || ev.DY == 0 || max(ev.DX, -ev.DX) >= max(ev.DY, -ev.DY) {
			return false
		}
		if scroll == nil {
			return true
		}
		actualY := ui.Untrack(scroll.Y)
		curY := actualY
		if hasPending {
			curY = pendingY
		}
		nextY := max(0, min(curY+ev.DY, ui.Untrack(scroll.MaxY)))
		if nextY != curY {
			pendingY = nextY
			hasPending = nextY != actualY
			scroll.ScrollTo(0, nextY)
		}
		return true
	}
}

func renderUnifiedCodeRows(
	p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks,
	diff *model.FileDiff, layout *app.DiffRowLayout, readonly bool, fontSize, lineH float32, contentMinW func() float32, onMeasure func(float32),
) {
	// Precompute word-diff fallback pairs for consecutive deletion/addition lines without changed tokens.
	wordPairs := computeFallbackWordPairs(diff)

	ui.ScrollView().TrackScroll(st.DiffScroll).OnScroll(verticalDominantScrollHandler(st.DiffScroll)).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// Group rows into hunk/gap/code blocks so hunk headers stay full-width while code lines scroll horizontally cleanly.
		rows := layout.Rows
		i := 0
		for i < len(rows) {
			r := rows[i]
			switch r.Kind {
			case app.DiffRowHunk:
				renderHunkHeader(p, st, state, act, hooks, diff, r.Hunk, readonly)
				i++
			case app.DiffRowGap:
				renderGapRow(p, st, r)
				i++
			default:
				start := i
				for i < len(rows) && rows[i].Kind != app.DiffRowHunk && rows[i].Kind != app.DiffRowGap {
					i++
				}
				block := rows[start:i]
				ui.ScrollView().Style(s.Width(s.Fill), s.Overflow(s.ScrollX), s.NoShrink(true)).Children(func() {
					ui.Column().Style(s.MinWidth(contentMinW), s.Width(s.Fill), s.Padding(4, 0)).Children(func() {
						for _, row := range block {
							if row.Kind == app.DiffRowContext {
								if row.Right > 0 && row.Right <= len(diff.NewLines) {
									var toks []model.HighlightToken
									if row.Right-1 < len(diff.NewTokens) {
										toks = diff.NewTokens[row.Right-1]
									}
									renderUnifiedLine(p, model.DiffLine{
										Kind:    model.DiffContext,
										Text:    diff.NewLines[row.Right-1],
										OldLine: row.Left,
										NewLine: row.Right,
										Tokens:  toks,
									}, nil, fontSize, lineH, onMeasure)
								}
								continue
							}
							if row.Hunk >= 0 && row.Hunk < len(diff.Hunks) && row.Left >= 0 && row.Left < len(diff.Hunks[row.Hunk].Lines) {
								line := diff.Hunks[row.Hunk].Lines[row.Left]
								renderUnifiedLine(p, line, wordPairs[[2]int{row.Hunk, row.Left}], fontSize, lineH, onMeasure)
							}
						}
					})
				})
			}
		}
	})
}

func renderSplitCodeRows(
	p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks,
	diff *model.FileDiff, layout *app.DiffRowLayout, readonly bool, fontSize, lineH, paneFloor float32, sideMinW func() float32, onMeasure func(float32),
) {
	wordPairs := computeFallbackWordPairs(diff)
	type splitPaneSync struct {
		state    *ui.ScrollState
		hasSent  bool
		sent     float32
		prevSent float32
	}
	var panes []*splitPaneSync
	var sharedX float32
	maxPaneX := func() float32 {
		var mx float32
		for _, pane := range panes {
			mx = max(mx, ui.Untrack(pane.state.MaxX))
		}
		if mx == 0 {
			mx = max(0, ui.Untrack(sideMinW)-paneFloor)
		}
		return mx
	}
	syncFrom := func(src *splitPaneSync, x float32) {
		mx := ui.Untrack(src.state.MaxX)
		if src.hasSent {
			if x == src.sent || (x >= mx-0.5 && src.sent > mx) {
				src.hasSent = false
				return
			}
			if x == src.prevSent {
				return
			}
		}
		// Never let a narrower pane's clamped ceiling pull wider panes back.
		if x == sharedX || (x >= mx-0.5 && sharedX > mx) {
			return
		}
		src.hasSent = false
		sharedX = x
		for _, pane := range panes {
			if pane == src {
				continue
			}
			pmx := ui.Untrack(pane.state.MaxX)
			curX := ui.Untrack(pane.state.X)
			if curX == x || (pmx > 0 && curX == min(x, pmx)) {
				continue
			}
			pane.prevSent = curX
			if pane.hasSent {
				pane.prevSent = pane.sent
			}
			pane.sent = x
			pane.hasSent = true
			pane.state.ScrollTo(x, ui.Untrack(pane.state.Y))
		}
	}
	// Apply horizontal wheel/trackpad scrolls to all panes before ScrollState.apply runs,
	// so consecutive-frame scrolls across opposite panes never get overwritten by stale sync targets.
	handlePaneScroll := func(ev ui.ScrollEvent) bool {
		dx, dy := ev.DX, ev.DY
		if ev.Mods&ui.Shift != 0 && dx == 0 {
			dx, dy = dy, 0
		}
		if dx == 0 || max(dx, -dx) < max(dy, -dy) {
			return false
		}
		next := max(0, min(sharedX+dx, maxPaneX()))
		if next == sharedX {
			return false
		}
		sharedX = next
		for _, pane := range panes {
			curX := ui.Untrack(pane.state.X)
			pane.prevSent = curX
			if pane.hasSent {
				pane.prevSent = pane.sent
			}
			pane.sent = next
			pane.hasSent = true
			pane.state.ScrollTo(next, ui.Untrack(pane.state.Y))
		}
		return true
	}
	attachPane := func() *ui.ScrollState {
		ps := &splitPaneSync{state: ui.NewScrollState()}
		panes = append(panes, ps)
		ui.OnCleanup(func() {
			panes = slices.DeleteFunc(panes, func(item *splitPaneSync) bool { return item == ps })
		})
		ui.Watch(ps.state.X, func(x, _ float32) { syncFrom(ps, x) })
		ui.Watch(ps.state.MaxX, func(_, _ float32) {
			if mx := maxPaneX(); sharedX > mx {
				sharedX = mx
			}
		})
		if sharedX > 0 {
			ps.sent, ps.hasSent = sharedX, true
			ps.state.ScrollTo(sharedX, 0)
		}
		return ps.state
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// Split column labels
		ui.Row().Style(
			s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Background(p.BgSidebar),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Row().Style(s.Grow(1), s.Basis(0), s.Padding(0, 12), s.Align(s.Center)).Children(func() {
				ui.Text("Before").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
			})
			hairlineV(p)
			ui.Row().Style(s.Grow(1), s.Basis(0), s.Padding(0, 12), s.Align(s.Center)).Children(func() {
				ui.Text("After").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
			})
		})

		ui.ScrollView().TrackScroll(st.DiffScroll).OnScroll(verticalDominantScrollHandler(st.DiffScroll)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			rows := layout.Rows
			i := 0
			for i < len(rows) {
				r := rows[i]
				switch r.Kind {
				case app.DiffRowHunk:
					renderHunkHeader(p, st, state, act, hooks, diff, r.Hunk, readonly)
					i++
				case app.DiffRowGap:
					renderGapRow(p, st, r)
					i++
				default:
					start := i
					for i < len(rows) && rows[i].Kind != app.DiffRowHunk && rows[i].Kind != app.DiffRowGap {
						i++
					}
					block := rows[start:i]
					// Each split block owns its own ScrollState pair because MyGo binds a ScrollState to one element.
					leftScroll, rightScroll := attachPane(), attachPane()
					ui.Row().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
						ui.ScrollView().TrackScroll(leftScroll).OnScroll(handlePaneScroll).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Overflow(s.ScrollX)).Children(func() {
							ui.Column().Style(s.MinWidth(sideMinW), s.Width(s.Fill), s.Padding(4, 0)).Children(func() {
								for _, row := range block {
									renderSplitSideLine(p, diff, row, true, wordPairs, fontSize, lineH, onMeasure)
								}
							})
						})
						hairlineV(p)
						ui.ScrollView().TrackScroll(rightScroll).OnScroll(handlePaneScroll).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Overflow(s.ScrollX)).Children(func() {
							ui.Column().Style(s.MinWidth(sideMinW), s.Width(s.Fill), s.Padding(4, 0)).Children(func() {
								for _, row := range block {
									renderSplitSideLine(p, diff, row, false, wordPairs, fontSize, lineH, onMeasure)
								}
							})
						})
					})
				}
			}
		})
	})
}

func renderHunkHeader(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, diff *model.FileDiff, hunkIdx int, readonly bool) {
	if hunkIdx < 0 || hunkIdx >= len(diff.Hunks) {
		return
	}
	h := diff.Hunks[hunkIdx]
	header := h.Header
	if header == "" {
		header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
	}
	if h.Scope != "" && !strings.Contains(header, h.Scope) {
		header += " " + h.Scope
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(MinTouchTarget), s.Padding(0, 10, 0, 14), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.HunkHeaderBg),
		s.BorderWidth(1, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(header).Style(
			s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(11.5),
			s.TextColor(p.HunkHeaderText), s.SingleLine(true), s.Ellipsis("…"),
		)
		if !readonly && !IsConflictedChange(state, state.File.Path) {
			hunkBlocked := !state.CanWrite || state.Busy != "" || diff.Truncated || diff.TooLarge || diff.IsBinary || diff.OldPath != ""
			idx := hunkIdx
			if !state.File.Staged {
				ui.ButtonBase().Label(fmt.Sprintf("Discard hunk #%d", idx+1)).Disabled(hunkBlocked).OnClick(func() {
					hooks.light()
					st.SheetHunkIndex = idx
					st.SheetHunkFile = state.File
					st.OpenSheet(SheetDiscardHunkConfirm, state.Target)
				}).Style(
					s.MinHeight(MinTouchTarget), s.Padding(0, 2), s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true), s.Disabled(s.Opacity(0.38)),
				).Children(func() {
					ui.Box().Style(s.Padding(5, 8), s.Radius(6), s.Background(p.DangerBg)).Children(func() {
						ui.Text("Discard").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Danger), s.SingleLine(true))
					})
				})
			}

			btnLabel := "Stage Hunk"
			if state.File.Staged {
				btnLabel = "Unstage"
			}
			ui.ButtonBase().Label(fmt.Sprintf("%s #%d", btnLabel, idx+1)).Disabled(hunkBlocked).OnClick(func() {
				hooks.light()
				if act.Hunk != nil {
					act.Hunk(state.Target, state.File, idx)
				}
			}).Style(
				s.MinHeight(MinTouchTarget), s.Padding(0, 2), s.Align(s.Center), s.Justify(s.Center),
				s.NoShrink(true), s.Disabled(s.Opacity(0.38)),
			).Children(func() {
				ui.Box().Style(s.Padding(5, 9), s.Radius(6), s.Background(p.AccentSubtle)).Children(func() {
					ui.Text(btnLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Accent), s.SingleLine(true))
				})
			})
		}
	})
}

func renderGapRow(p theme.Palette, st *UIState, r app.DiffRow) {
	step := min(20, r.GapRemain)
	label := fmt.Sprintf("Show %d more lines (%d left)", step, r.GapRemain)
	ui.ButtonBase().Label(label).OnClick(func() {
		cur := st.GapExpansions.Peek()
		next := make(map[int]app.GapExpansion, len(cur)+1)
		for k, v := range cur {
			next[k] = v
		}
		exp := next[r.Hunk]
		if r.GapEdge == app.GapEdgeTop {
			exp.Tail += step
		} else {
			exp.Head += step
		}
		next[r.Hunk] = exp
		st.GapExpansions.Set(next)
	}).Style(
		s.Width(s.Fill), s.MinHeight(36), s.Padding(0, 14), s.Align(s.Center), s.Justify(s.Center),
		s.NoShrink(true), s.Background(p.BgPane), s.Hover(s.Background(p.BgHover)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(label).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.Accent))
	})
}

func renderUnifiedLine(p theme.Palette, line model.DiffLine, fallbackRange *[2]int, fontSize, lineH float32, onMeasure func(float32)) {
	bg, sign, signCol, wordBg := p.BgCanvas, " ", p.TextMuted, s.Transparent
	switch line.Kind {
	case model.DiffAddition:
		bg, sign, signCol, wordBg = p.AddedBg, "+", p.Added, p.AddedWordBg
	case model.DiffDeletion:
		bg, sign, signCol, wordBg = p.RemovedBg, "−", p.Removed, p.RemovedWordBg
	case model.DiffMeta:
		bg = p.HunkHeaderBg
	}

	ui.Row().Style(
		s.Width(s.Fill), s.Height(lineH), s.Padding(0, 12, 0, 4),
		s.Align(s.Center), s.Background(bg), s.NoShrink(true),
	).Children(func() {
		lineNumCell(p, line.OldLine)
		lineNumCell(p, line.NewLine)
		ui.Text(sign).Style(
			s.Width(20), s.Font(theme.FontMono), s.FontSize(fontSize), s.TextAlign(s.Center),
			s.TextColor(signCol), s.NoShrink(true),
		)
		renderCodeTextSpans(p, line, wordBg, fallbackRange, fontSize, onMeasure)
	})
}

func renderSplitSideLine(p theme.Palette, diff *model.FileDiff, row app.DiffRow, isLeft bool, wordPairs map[[2]int]*[2]int, fontSize, lineH float32, onMeasure func(float32)) {
	if row.Kind == app.DiffRowContext {
		lineNo := row.Right
		if isLeft {
			lineNo = row.Left
		}
		var text string
		var toks []model.HighlightToken
		if row.Right > 0 && row.Right <= len(diff.NewLines) {
			text = diff.NewLines[row.Right-1]
			if row.Right-1 < len(diff.NewTokens) {
				toks = diff.NewTokens[row.Right-1]
			}
		}
		renderSingleSplitCell(p, &model.DiffLine{Kind: model.DiffContext, Text: text, OldLine: lineNo, NewLine: lineNo, Tokens: toks}, isLeft, nil, fontSize, lineH, onMeasure)
		return
	}
	idx := row.Right
	if isLeft {
		idx = row.Left
	}
	if idx < 0 || row.Hunk < 0 || row.Hunk >= len(diff.Hunks) || idx >= len(diff.Hunks[row.Hunk].Lines) {
		renderSingleSplitCell(p, nil, isLeft, nil, fontSize, lineH, onMeasure)
		return
	}
	line := diff.Hunks[row.Hunk].Lines[idx]
	renderSingleSplitCell(p, &line, isLeft, wordPairs[[2]int{row.Hunk, idx}], fontSize, lineH, onMeasure)
}

func renderSingleSplitCell(p theme.Palette, line *model.DiffLine, isLeft bool, fallbackRange *[2]int, fontSize, lineH float32, onMeasure func(float32)) {
	if line == nil {
		ui.Row().Style(s.Width(s.Fill), s.Height(lineH), s.Background(p.BgPane), s.NoShrink(true))
		return
	}
	bg, sign, signCol, wordBg := p.BgCanvas, " ", p.TextMuted, s.Transparent
	switch line.Kind {
	case model.DiffAddition:
		bg, sign, signCol, wordBg = p.AddedBg, "+", p.Added, p.AddedWordBg
	case model.DiffDeletion:
		bg, sign, signCol, wordBg = p.RemovedBg, "−", p.Removed, p.RemovedWordBg
	}
	n := line.NewLine
	if isLeft {
		n = line.OldLine
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Height(lineH), s.Padding(0, 10, 0, 4),
		s.Align(s.Center), s.Background(bg), s.NoShrink(true),
	).Children(func() {
		lineNumCell(p, n)
		ui.Text(sign).Style(
			s.Width(16), s.Font(theme.FontMono), s.FontSize(fontSize), s.TextAlign(s.Center),
			s.TextColor(signCol), s.NoShrink(true),
		)
		renderCodeTextSpans(p, *line, wordBg, fallbackRange, fontSize, onMeasure)
	})
}

func lineNumCell(p theme.Palette, n int) {
	txt := ""
	if n > 0 {
		txt = fmt.Sprintf("%d", n)
	}
	ui.Text(txt).Style(
		s.Width(28), s.Font(theme.FontMono), s.FontSize(11), s.FontFeatures("tnum"),
		s.TextAlign(s.End), s.TextColor(p.TextMuted), s.Padding(0, 4, 0, 0), s.NoShrink(true),
	)
}

func diffLineHasInk(line model.DiffLine) bool {
	if strings.TrimRightFunc(line.Text, unicode.IsSpace) != "" {
		return true
	}
	for _, tok := range line.Tokens {
		if strings.TrimRightFunc(tok.Text, unicode.IsSpace) != "" {
			return true
		}
	}
	return false
}

func renderCodeTextSpans(p theme.Palette, line model.DiffLine, wordBg s.Color, fallbackRange *[2]int, fontSize float32, onMeasure func(float32)) {
	var el ui.Element
	switch {
	case len(line.Tokens) > 0:
		spans := make([]ui.Span, 0, len(line.Tokens))
		for _, tok := range line.Tokens {
			col, italic := p.SyntaxStyle(tok.Type)
			attrs := []s.Attr{s.TextColor(col)}
			if italic {
				attrs = append(attrs, s.Italic(true))
			}
			if tok.Changed && wordBg.IsSet() {
				attrs = append(attrs, s.Background(wordBg))
			}
			spans = append(spans, ui.Span{Text: tok.Text, Style: s.Of(attrs...)})
		}
		el = ui.Spans(spans).Style(s.Font(theme.FontMono), s.FontSize(fontSize), s.TabSize(4), s.SingleLine(true), s.NoShrink(true))
	case fallbackRange != nil && wordBg.IsSet() && fallbackRange[0] >= 0 && fallbackRange[1] > fallbackRange[0] && fallbackRange[1] <= len(line.Text):
		a, b := fallbackRange[0], fallbackRange[1]
		var spans []ui.Span
		if a > 0 {
			spans = append(spans, ui.Span{Text: line.Text[:a], Style: s.TextColor(p.SynPlain)})
		}
		spans = append(spans, ui.Span{Text: line.Text[a:b], Style: s.Of(s.TextColor(p.TextPrimary), s.Background(wordBg))})
		if b < len(line.Text) {
			spans = append(spans, ui.Span{Text: line.Text[b:], Style: s.TextColor(p.SynPlain)})
		}
		el = ui.Spans(spans).Style(s.Font(theme.FontMono), s.FontSize(fontSize), s.TabSize(4), s.SingleLine(true), s.NoShrink(true))
	default:
		el = ui.Text(line.Text).Style(s.Font(theme.FontMono), s.FontSize(fontSize), s.TabSize(4), s.TextColor(p.SynPlain), s.SingleLine(true), s.NoShrink(true))
	}
	if onMeasure != nil {
		if !diffLineHasInk(line) {
			onMeasure(0)
			return
		}
		w, _ := el.MeasureWithin(1e30, 1e30)
		onMeasure(w)
	}
}

func computeFallbackWordPairs(diff *model.FileDiff) map[[2]int]*[2]int {
	out := map[[2]int]*[2]int{}
	if diff == nil {
		return out
	}
	for hi, h := range diff.Hunks {
		lines := h.Lines
		for i := 0; i < len(lines); {
			if lines[i].Kind != model.DiffDeletion {
				i++
				continue
			}
			dStart := i
			for i < len(lines) && lines[i].Kind == model.DiffDeletion {
				i++
			}
			aStart := i
			for i < len(lines) && lines[i].Kind == model.DiffAddition {
				i++
			}
			pairCount := min(aStart-dStart, i-aStart)
			for k := range pairCount {
				di, ai := dStart+k, aStart+k
				if hasChangedToken(lines[di].Tokens) || hasChangedToken(lines[ai].Tokens) {
					continue
				}
				dr, ar := diffWordSpan(lines[di].Text, lines[ai].Text)
				if dr[1] > dr[0] {
					v := dr
					out[[2]int{hi, di}] = &v
				}
				if ar[1] > ar[0] {
					v := ar
					out[[2]int{hi, ai}] = &v
				}
			}
		}
	}
	return out
}

func hasChangedToken(toks []model.HighlightToken) bool {
	for _, t := range toks {
		if t.Changed {
			return true
		}
	}
	return false
}

func diffWordSpan(oldStr, newStr string) ([2]int, [2]int) {
	a := []rune(oldStr)
	b := []rune(newStr)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	// Snap prefix back to word boundary when mid-word.
	for prefix > 0 && prefix < len(a) && isWordRune(a[prefix-1]) && isWordRune(a[prefix]) {
		prefix--
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	oldBytesStart := len(string(a[:prefix]))
	oldBytesEnd := len(string(a[:len(a)-suffix]))
	newBytesStart := len(string(b[:prefix]))
	newBytesEnd := len(string(b[:len(b)-suffix]))
	return [2]int{oldBytesStart, oldBytesEnd}, [2]int{newBytesStart, newBytesEnd}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func renderHistoryDiffBottomDock(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	files := state.CommitFiles
	total := len(files)
	idx := -1
	for i, f := range files {
		if f.Path == state.File.Path {
			idx = i
			break
		}
	}
	ui.Row().Label("History diff bar").Style(
		s.Width(s.Fill), s.MinHeight(56), s.Padding(6, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong),
	).Children(func() {
		iconBtn(p, icBackChevron, 18, p.TextSecondary, "Previous file in commit", idx <= 0, func() {
			hooks.selection()
			if act.ShowFile != nil && idx > 0 {
				next := mobile.File{Path: files[idx-1].Path, Commit: state.File.Commit}
				act.ShowFile(state.Target, next, fileOptionsForTarget(st, state.File, next, state.Options))
			}
		})
		posText := "—"
		if idx >= 0 && total > 0 {
			posText = fmt.Sprintf("%d / %d", idx+1, total)
		}
		ui.Text(posText).Style(
			s.Font(theme.FontMono), s.FontSize(12.5), s.FontFeatures("tnum"),
			s.TextColor(p.TextSecondary), s.NoShrink(true),
		)
		iconBtn(p, icRightChevron, 18, p.TextSecondary, "Next file in commit", idx < 0 || idx >= total-1, func() {
			hooks.selection()
			if act.ShowFile != nil && idx >= 0 && idx < total-1 {
				next := mobile.File{Path: files[idx+1].Path, Commit: state.File.Commit}
				act.ShowFile(state.Target, next, fileOptionsForTarget(st, state.File, next, state.Options))
			}
		})
		ui.Box().Style(s.Grow(1))
		secondaryBtn(p, "Back to commit", false, func() {
			hooks.selection()
			if act.ShowFile != nil {
				act.ShowFile(state.Target, mobile.File{}, state.Options)
			}
		})
	})
}

func renderDiffBottomDock(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	ordered := OrderedChanges(state.Changes)
	change, idx, ok := ChangeByPath(ordered, state.File.Path)
	total := len(ordered)
	allStaged := ok && change.Staged != nil && change.Unstaged == nil
	partial := ok && change.Staged != nil && change.Unstaged != nil
	isConflicted := ok && IsConflictedChange(state, state.File.Path)
	totalStaged := CountStagedFiles(state.Changes)

	btnLabel := "+ Stage File"
	if isConflicted {
		btnLabel = "Resolve file…"
	} else if allStaged {
		btnLabel = "− Unstage File"
	} else if partial {
		btnLabel = "+ Stage Rest"
	}
	disabled := !state.CanWrite || state.Busy != "" || !ok || (isConflicted && act.ResolveConflict == nil)

	ui.Row().Label("Diff bar").Style(
		s.Width(s.Fill), s.MinHeight(60), s.Padding(8, 10), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong),
	).Children(func() {
		iconBtn(p, icBackChevron, 18, p.TextSecondary, "Previous file", !ok || idx <= 0, func() {
			if act.ShowFile != nil && idx > 0 {
				prev := ordered[idx-1]
				file := mobile.File{Path: prev.Path, Staged: prev.Unstaged == nil}
				act.ShowFile(state.Target, file, fileOptionsForTarget(st, state.File, file, state.Options))
			}
		})
		posText := "—"
		if ok && total > 0 {
			posText = fmt.Sprintf("%d/%d", idx+1, total)
		}
		ui.Text(posText).Style(
			s.Font(theme.FontMono), s.FontSize(12.5), s.FontFeatures("tnum"),
			s.TextColor(p.TextSecondary), s.NoShrink(true),
		)
		iconBtn(p, icRightChevron, 18, p.TextSecondary, "Next file", !ok || idx >= total-1, func() {
			if act.ShowFile != nil && idx >= 0 && idx < total-1 {
				next := ordered[idx+1]
				file := mobile.File{Path: next.Path, Staged: next.Unstaged == nil}
				act.ShowFile(state.Target, file, fileOptionsForTarget(st, state.File, file, state.Options))
			}
		})
		ui.Box().Style(s.Grow(1)).Children(func() {
			if allStaged {
				secondaryBtn(p, btnLabel, disabled, func() {
					hooks.light()
					if act.Stage != nil {
						act.Stage(state.Target, state.File.Path, true)
					}
				}).Style(s.Width(s.Fill), s.Padding(0, 6))
			} else {
				primaryBtn(p, btnLabel, disabled, func() {
					hooks.light()
					if isConflicted {
						st.SheetFilePath = state.File.Path
						st.OpenSheet(SheetFileMenu, state.Target)
						return
					}
					if act.Stage != nil {
						act.Stage(state.Target, state.File.Path, false)
					}
				}).Style(s.Width(s.Fill), s.MinHeight(MinTouchTarget), s.Padding(0, 6))
			}
		})
		if totalStaged > 0 {
			secondaryBtn(p, fmt.Sprintf("Commit (%d)", totalStaged), !state.CanWrite || state.Busy != "" || state.Operation.InProgress || state.Operation.HasConflicts, func() {
				hooks.selection()
				st.OpenSheet(SheetCommit, state.Target)
			}).Style(s.Padding(0, 8))
		}
	})
}
