package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func compareBadge(p theme.Palette, label string) {
	fg, bg, border := p.Accent, p.AccentSubtle, p.Accent.Alpha(.45)
	if label == "B" {
		fg, bg, border = p.CompareBadgeB, p.CompareBadgeBBg, p.CompareBadgeB.Alpha(.45)
	}
	ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Children(func() {
		ui.Text(label).Style(s.Font(theme.FontMono), s.FontSize(10.5), s.FontWeight(s.Bold), s.TextColor(fg))
	})
}

func compareInspector(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, diffView func()) {
	size := ui.Current().Size()
	ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...).Children(func() {
		ui.Dynamic(func() {
			p, vm := palette(), read()
			width := size.Get().Width
			if splits.Col1Visible.Get() {
				width -= splits.WorkspaceWidth.Get() + 1
			}
			if splits.Col2Visible.Get() {
				width -= splits.RepoNavWidth.Get() + 1
			}
			wide := width >= 480+max(0, p.FontCaption-11)*26
			ui.Row().Style(s.Width(s.Fill), s.Height(p.InspectorBarHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(6),
				s.Align(s.Center), s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
				Children(func() {
					text := func(label string) {
						ui.Text(label).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.NoShrink(true))
					}
					label := func(side, value string) {
						compareBadge(p, side)
						ui.Text(value).Tooltip(value).Style(s.MinWidth(0), s.MaxWidth(140), s.Shrink(1), s.Font(theme.FontMono),
							s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					}
					if wide {
						text("Comparing")
					}
					label("A", vm.CompareLabelA)
					text("↔")
					label("B", vm.CompareLabelB)
					if wide && !vm.CompareFilesLoading && !vm.CompareFilesFailed {
						telemetryNum(p, fmt.Sprintf("%d files", len(vm.CompareFiles)), p.TextMuted)
						var additions, deletions int
						for _, file := range vm.CompareFiles {
							additions += file.Additions
							deletions += file.Deletions
						}
						fileStats(p, additions, deletions, p.Added, p.Removed)
					}
					ui.Spacer()
					height := max(20, p.SearchHeight-4)
					compact := p
					compact.FontBodySm = min(p.FontBodySm, 14)
					ActionButton(compact, "Swap ↔", BtnSecondary, false, act.SwapCompare).Style(s.Height(height), s.Padding(0, 5), s.NoShrink(true))
					ActionButton(compact, "Clear ✕", BtnGhost, false, act.ClearCompare).Style(s.Height(height), s.Padding(0, 5), s.NoShrink(true)).
						Tooltip("Exit Compare Mode (Esc)")
				})
		})
		ui.DynamicOn(func() bool {
			vm := read()
			return !vm.CompareFilesLoading && len(vm.CompareFiles) == 0
		}, func(empty bool) {
			if empty {
				ui.Dynamic(func() {
					vm := read()
					message := "No differences between " + vm.CompareLabelA + " and " + vm.CompareLabelB
					if vm.CompareFilesFailed {
						message = "Could not compare " + vm.CompareLabelA + " and " + vm.CompareLabelB
					}
					EmptyState(palette(), message, "")
				})
				return
			}
			ui.Split(splits.CommitFilesWidth, func() {
				ui.Column().Style(paneStyle...).Children(func() {
					fileActions := act
					fileActions.SelectFile = func(path string, _ bool) {
						if act.SelectCompareFile != nil {
							act.SelectCompareFile(path)
						}
					}
					fileTree(read, palette, fileActions, newCollapsedFolders(), func(vm *ViewModel) []model.FileChange { return vm.CompareFiles },
						ungroupedFiles, func(p theme.Palette, _ *ViewModel) { EmptyState(p, "Loading comparison…", "") })
				})
			}, diffView).Limits(ui.SplitLimits{FirstMin: theme.HistoryFilesMinWidth, FirstMax: theme.HistoryFilesMaxWidth,
				SecondMin: theme.HistoryDiffMinWidth}).Reset(theme.HistoryFilesDefaultWidth).Style(paneStyle...)
		})
	})
}
