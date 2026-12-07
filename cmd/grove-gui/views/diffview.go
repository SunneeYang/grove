package views

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type diffRowKind uint8

const (
	diffRowHunk diffRowKind = iota
	diffRowUnified
	diffRowSplit
)

type diffRow struct {
	id    int
	kind  diffRowKind
	hunk  model.DiffHunk
	line  model.DiffLine
	left  *model.DiffLine
	right *model.DiffLine
}

// DiffView renders the right-hand hero diff canvas with sticky file header,
// large-file/binary protection, Unified/Side-by-Side modes, and ui.List
// window virtualization so only visible rows are built per frame.
func DiffView(p theme.Palette, vm ViewModel, act Actions) ui.Element {
	return ui.Column().
		Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(s.Fill),
			s.MinHeight(0),
			s.Background(p.BgCanvas),
			s.Overflow(s.Clip),
		).
		Children(func() {
			if vm.SelectedRepo == nil {
				EmptyState(p, "Select a repository", "Choose a repository or worktree from the sidebar to inspect changes.")
				return
			}
			if vm.DiffLoading {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					ui.Spinner().Style(s.TextColor(p.Accent))
					ui.Text("Loading diff…").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
				})
				return
			}
			if vm.CurrentDiff == nil {
				diffEmptyState(p, vm, act)
				return
			}

			diff := vm.CurrentDiff
			addCount, delCount := countDiffStats(diff)
			diffFileHeader(p, vm, diff, addCount, delCount, act)

			if diff.IsBinary || diff.TooLarge {
				diffProtectionCard(p, vm, diff, act)
				return
			}

			rows, maxChars := flattenDiffRows(diff, vm.SideBySide)
			if len(rows) == 0 {
				EmptyState(p, "No textual diff", "File has no line changes to display.")
				return
			}

			list := ui.List(rows, func(r diffRow) int { return r.id }, func(r diffRow, _ ui.ListRow) {
				switch r.kind {
				case diffRowHunk:
					diffHunkHeaderRow(p, vm, r.hunk, act)
				case diffRowUnified:
					DiffLineView(p, r.line, true)
				case diffRowSplit:
					diffSplitLineRow(p, r.left, r.right)
				}
			}).
				EstimatedRowHeight(p.DiffLineHeight).
				Overscan(16)

			if !vm.SideBySide {
				rowWidth := 2*p.GutterColWidth + 40 + float32(maxChars)*p.DiffCharWidth
				if rowWidth > 480 {
					list = list.RowWidth(rowWidth)
				}
			}

			list.Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			)
		})
}

func diffEmptyState(p theme.Palette, vm ViewModel, act Actions) {
	if vm.MiddleTab == TabChanges && len(vm.Changes) == 0 {
		branch := vm.SelectedRepo.Branch
		if vm.SelectedWorktree != nil && vm.SelectedWorktree.Branch != "" {
			branch = vm.SelectedWorktree.Branch
		}
		subtitle := "No uncommitted changes."
		if branch != "" {
			subtitle = fmt.Sprintf("Working tree is clean on %s.", branch)
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Padding(24),
			s.Gap(10),
		).Children(func() {
			ui.Text("Working tree clean").Style(
				s.FontSize(p.FontModalTitle),
				s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary),
			)
			ui.Text(subtitle).Style(
				s.FontSize(p.FontBodySm),
				s.TextColor(p.TextMuted),
			)
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ActionButton(p, "Review Branch", BtnSecondary, false, func() {
					if act.SetMiddleTab != nil {
						act.SetMiddleTab(TabBranch)
					}
				})
				ActionButton(p, "Commit History", BtnSecondary, false, func() {
					if act.SetMiddleTab != nil {
						act.SetMiddleTab(TabHistory)
					}
				})
			})
		})
		return
	}
	EmptyState(p, "Select a file to inspect diff", "Choose a file from the list to view syntax-highlighted changes.")
}

func diffFileHeader(p theme.Palette, vm ViewModel, diff *model.FileDiff, adds, dels int, act Actions) {
	activeMode := 0
	if vm.SideBySide {
		activeMode = 1
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(p.SearchHeight+2), s.Padding(0, 10), s.Gap(6), s.Align(s.Center),
		s.Background(p.BgPane), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			GitStatusBadge(p, diff.Status)
			diffBreadcrumb(p, diff.OldPath, diff.Path)
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				if vm.MiddleTab != TabHistory {
					fileStats(p, adds, dels, p.Added, p.Removed)
				}
				if diff.Truncated {
					Badge(p, "truncated", p.HealthWarn, p.HealthWarn.Alpha(0.14))
				}
				SegmentedControl(p, []string{"Unified", "Side-by-Side"}, activeMode, false, func(idx int) {
					if idx != activeMode {
						safeCall(act.ToggleSideBySide)
					}
				})
			})
		})
}

func diffBreadcrumb(p theme.Palette, oldPath, path string) {
	tip := filePathLabel(oldPath, path)
	context := ui.Current()
	button := ui.ButtonBase().Label(tip).Tooltip(tip).OnClick(func() { context.WriteClipboard(tip) }).
		Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Overflow(s.Clip), s.Cursor(s.CursorPointer))
	size := button.Size()
	button.Children(func() {
		ui.Dynamic(func() {
			characters := max(1, int(size.Get().Width/(p.FontCaption*0.62)))
			if oldPath != "" && oldPath != path {
				budget := max(1, (characters-3)/2)
				ui.Text(middleTruncate(oldPath, budget)+" → ").Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
					s.TextColor(p.TextMuted), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				characters -= min(budget, utf8.RuneCountInString(oldPath)) + 3
			}
			dir, base := splitDirBase(path)
			if budget := characters - utf8.RuneCountInString(base); dir != "" && budget > 0 {
				if budget <= 4 {
					dir = "…/"
				}
				ui.Text(middleTruncate(dir, budget)).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
					s.TextColor(p.TextMuted), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			}
			ui.Text(middleTruncate(base, max(1, characters))).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
				s.FontWeight(s.Medium), s.TextColor(p.TextPrimary), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
}

func middleTruncate(path string, limit int) string {
	if limit < 1 {
		return ""
	}
	runes := []rune(path)
	if len(runes) <= limit {
		return path
	}
	prefix := (limit - 1) / 2
	suffix := limit - 1 - prefix
	return string(runes[:prefix]) + "…" + string(runes[len(runes)-suffix:])
}

func diffProtectionCard(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions) {
	title := "Large diff collapsed"
	subtitle := "Collapsed to keep native frame rendering responsive."
	if diff.IsBinary {
		title = "Binary file changed"
		subtitle = "Binary content cannot be shown as a text diff."
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(24),
	).Children(func() {
		ui.Column().Style(
			s.Width(420),
			s.MaxWidth(s.Fill),
			s.Padding(20),
			s.Gap(10),
			s.Radius(theme.RadiusLg),
			s.Background(p.BgElevated),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Shadow(cardShadow),
		).Children(func() {
			ui.Text(title).Style(
				s.FontSize(p.FontModalTitle),
				s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if diff.FileBytes > 0 {
					Badge(p, FormatBytes(diff.FileBytes), p.TextSecondary, p.BgControl)
				}
				if diff.TotalLines > 0 {
					Badge(p, fmt.Sprintf("%d lines", diff.TotalLines), p.TextSecondary, p.BgControl)
				}
			})
			ui.Text(subtitle).Style(
				s.FontSize(p.FontBodySm),
				s.TextColor(p.TextSecondary),
			)
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.MarginTop(4)).Children(func() {
				if !diff.IsBinary {
					ActionButton(p, "Force Load Diff", BtnPrimary, false, act.ForceLoadDiff)
				}
				ActionButton(p, "Open in Cursor", BtnSecondary, vm.SelectedWorktreePath == "", func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolEditor)
					}
				})
			})
		})
	})
}

func diffHunkHeaderRow(p theme.Palette, vm ViewModel, hunk model.DiffHunk, act Actions) {
	header := strings.TrimSpace(hunk.Header)
	if header == "" {
		header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldCount, hunk.NewStart, hunk.NewCount)
	}
	spans := []ui.Span{{Text: header}}
	if rest, ok := strings.CutPrefix(header, "@@"); ok {
		if ranges, suffix, found := strings.Cut(rest, "@@"); found {
			spans = []ui.Span{
				{Text: "@@" + ranges + "@@", Style: s.TextColor(p.Accent.Alpha(0.85))},
				{Text: suffix},
			}
		}
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(p.HunkHeaderHeight),
		s.Padding(0, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Background(p.HunkHeaderBg),
		s.BorderWidth(1, 0, 1, 0),
		s.BorderColor(p.BorderHairline),
	).Children(func() {
		if vm.MiddleTab == TabChanges && act.StageHunk != nil {
			h := hunk
			if vm.SelectedFileStaged {
				HunkActionPill(p, "Unstage Hunk", false, func() { act.StageHunk(h, true) })
			} else {
				HunkActionPill(p, "Stage Hunk", false, func() { act.StageHunk(h, false) })
			}
		}
		ui.Spans(spans).Style(
			s.MinWidth(0),
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.TextColor(p.HunkHeaderText),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
	})
}

func diffSplitLineRow(p theme.Palette, left, right *model.DiffLine) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(p.DiffLineHeight),
		s.Align(s.Center),
	).Children(func() {
		diffSplitCell(p, left, true)
		HairlineV(p)
		diffSplitCell(p, right, false)
	})
}

func diffSplitCell(p theme.Palette, line *model.DiffLine, isLeft bool) {
	if line == nil {
		ui.Box().Style(
			s.Grow(1),
			s.Basis(0),
			s.MinWidth(0),
			s.Height(p.DiffLineHeight),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Background(p.BgPane),
			s.Overflow(s.Clip),
		).Children(func() {
			gutterNum(p, 0)
			HairlineV(p)
		})
		return
	}

	rowBg := p.BgCanvas
	barCol := s.Transparent
	sign := " "
	signCol := p.TextMuted
	lineNum := line.NewLine
	if isLeft {
		lineNum = line.OldLine
	}

	switch line.Kind {
	case model.DiffAddition:
		rowBg = p.AddedBg
		barCol = p.Added
		sign = "+"
		signCol = p.Added
	case model.DiffDeletion:
		rowBg = p.RemovedBg
		barCol = p.Removed
		sign = "-"
		signCol = p.Removed
	case model.DiffMeta:
		rowBg = p.HunkHeaderBg
		signCol = p.HunkHeaderText
	}

	ui.Row().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Height(p.DiffLineHeight),
		s.Align(s.Center),
		s.Background(rowBg),
		s.Overflow(s.Clip),
	).Children(func() {
		gutterNum(p, lineNum)
		HairlineV(p)
		ui.Box().Style(
			s.Width(2),
			s.Height(s.Fill),
			s.Background(barCol),
			s.NoShrink(true),
		)
		ui.Text(sign).Style(
			s.Width(14),
			s.TextAlign(s.Center),
			s.Font(theme.FontMono),
			s.FontSize(p.FontMono),
			s.FixedLineHeight(p.DiffLineHeight),
			s.TextColor(signCol),
			s.NoShrink(true),
			s.SingleLine(true),
		)

		codeStyle := s.Of(
			s.Font(theme.FontMono),
			s.FontSize(p.FontMono),
			s.FixedLineHeight(p.DiffLineHeight),
			s.NoWrap(true),
			s.TabSize(4),
			s.Grow(1),
			s.MinWidth(0),
		)
		if len(line.Tokens) > 0 {
			ui.Spans(diffSpans(p, line.Tokens)).Style(codeStyle)
		} else {
			col := p.SynPlain
			if line.Kind == model.DiffMeta {
				col = p.HunkHeaderText
			}
			ui.Text(line.Text).Style(codeStyle, s.TextColor(col))
		}
	})
}

func flattenDiffRows(diff *model.FileDiff, sideBySide bool) ([]diffRow, int) {
	var rows []diffRow
	nextID := 1
	maxChars := 0

	for _, hunk := range diff.Hunks {
		rows = append(rows, diffRow{
			id:   nextID,
			kind: diffRowHunk,
			hunk: hunk,
		})
		nextID++

		if !sideBySide {
			for _, line := range hunk.Lines {
				if n := utf8.RuneCountInString(line.Text); n > maxChars {
					maxChars = n
				}
				rows = append(rows, diffRow{
					id:   nextID,
					kind: diffRowUnified,
					line: line,
				})
				nextID++
			}
			continue
		}

		// Side-by-side: pair contiguous deletion blocks with contiguous addition blocks.
		lines := hunk.Lines
		for i := 0; i < len(lines); {
			switch lines[i].Kind {
			case model.DiffDeletion:
				delStart := i
				for i < len(lines) && lines[i].Kind == model.DiffDeletion {
					i++
				}
				addStart := i
				for i < len(lines) && lines[i].Kind == model.DiffAddition {
					i++
				}
				dels := lines[delStart:addStart]
				adds := lines[addStart:i]
				pairs := max(len(dels), len(adds))
				for k := range pairs {
					var l, r *model.DiffLine
					if k < len(dels) {
						lc := dels[k]
						l = &lc
					}
					if k < len(adds) {
						rc := adds[k]
						r = &rc
					}
					rows = append(rows, diffRow{id: nextID, kind: diffRowSplit, left: l, right: r})
					nextID++
				}
			case model.DiffAddition:
				rc := lines[i]
				rows = append(rows, diffRow{id: nextID, kind: diffRowSplit, right: &rc})
				nextID++
				i++
			default:
				lc := lines[i]
				rc := lines[i]
				rows = append(rows, diffRow{id: nextID, kind: diffRowSplit, left: &lc, right: &rc})
				nextID++
				i++
			}
		}
	}
	return rows, maxChars
}

func countDiffStats(diff *model.FileDiff) (adds, dels int) {
	for _, h := range diff.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case model.DiffAddition:
				adds++
			case model.DiffDeletion:
				dels++
			}
		}
	}
	return adds, dels
}
