package views

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	conflictContextPadding   = 3
	conflictMinCollapseLines = 3
	conflictCollapseTrigger  = 8
	conflictBridgeWidth      = 22
	conflictColumnHeaderH    = 57
)

type conflictDisplayKind uint8

const (
	conflictDisplayRow conflictDisplayKind = iota
	conflictDisplayGap
	conflictDisplayCollapse
)

type conflictFlatRow struct {
	Kind        conflictDisplayKind
	RowIndex    int // Index into ConflictDiff.Rows when Kind == conflictDisplayRow
	GapID       int // Stable gap identifier when Kind == conflictDisplayGap
	GapStart    int // First row index hidden in gap
	GapCount    int // Number of hidden context rows
	RegionStart bool
	RegionIndex int
}

type conflictDisplayLayout struct {
	Rows            []conflictFlatRow
	RegionFirstRow  map[int]int // 1-based RegionIndex -> index in Rows
	MaxOursCols     int
	MaxTheirsCols   int
	LastContentRow  int
	TotalSourceRows int
}

func flattenConflictRows(c *model.ConflictDiff, expanded map[int]bool) conflictDisplayLayout {
	out := conflictDisplayLayout{
		RegionFirstRow:  make(map[int]int, len(c.Regions)),
		LastContentRow:  len(c.Rows) - 1,
		TotalSourceRows: len(c.Rows),
	}
	if len(c.Rows) == 0 {
		return out
	}

	n := len(c.Rows)
	for i := range n {
		if cell := c.Rows[i].Ours; cell != nil && !cell.Spacer {
			if cols := app.DiffDisplayCols(cell.Text); cols > out.MaxOursCols {
				out.MaxOursCols = cols
			}
		}
		if cell := c.Rows[i].Theirs; cell != nil && !cell.Spacer {
			if cols := app.DiffDisplayCols(cell.Text); cols > out.MaxTheirsCols {
				out.MaxTheirsCols = cols
			}
		}
	}

	emitRow := func(idx int, seenRegions map[int]bool) {
		r := c.Rows[idx]
		regStart := false
		if r.Kind == "conflict" && r.RegionIndex > 0 && !seenRegions[r.RegionIndex] {
			seenRegions[r.RegionIndex] = true
			regStart = true
			out.RegionFirstRow[r.RegionIndex] = len(out.Rows)
		}
		out.Rows = append(out.Rows, conflictFlatRow{
			Kind:        conflictDisplayRow,
			RowIndex:    idx,
			RegionStart: regStart,
			RegionIndex: r.RegionIndex,
		})
	}

	seenRegions := make(map[int]bool, len(c.Regions))
	gapID := 0
	for i := 0; i < n; {
		if c.Rows[i].Kind != "context" {
			emitRow(i, seenRegions)
			i++
			continue
		}
		start := i
		for i < n && c.Rows[i].Kind == "context" {
			i++
		}
		end := i
		runLen := end - start
		if runLen <= conflictCollapseTrigger {
			for k := start; k < end; k++ {
				emitRow(k, seenRegions)
			}
			continue
		}
		keepTop := conflictContextPadding
		keepBottom := conflictContextPadding
		if start == 0 {
			keepTop = 0
		}
		if end == n {
			keepBottom = 0
		}
		gapStart := start + keepTop
		gapEnd := end - keepBottom
		hidden := gapEnd - gapStart
		if hidden < conflictMinCollapseLines {
			for k := start; k < end; k++ {
				emitRow(k, seenRegions)
			}
			continue
		}
		gapID++
		for k := start; k < gapStart; k++ {
			emitRow(k, seenRegions)
		}
		if expanded[gapID] {
			out.Rows = append(out.Rows, conflictFlatRow{
				Kind:     conflictDisplayCollapse,
				GapID:    gapID,
				GapStart: gapStart,
				GapCount: hidden,
			})
			for k := gapStart; k < gapEnd; k++ {
				emitRow(k, seenRegions)
			}
		} else {
			out.Rows = append(out.Rows, conflictFlatRow{
				Kind:     conflictDisplayGap,
				GapID:    gapID,
				GapStart: gapStart,
				GapCount: hidden,
			})
		}
		for k := gapEnd; k < end; k++ {
			emitRow(k, seenRegions)
		}
	}
	return out
}

// conflictAbsenceFromCode maps all 7 Git porcelain v2 unmerged XY codes to
// stage 2 (Ours) and stage 3 (Theirs) absence. When code is empty or unrecognized
// (e.g. legacy 1-letter "U"), known is false so callers never mislabel a deletion
// as a safe replacement.
func conflictAbsenceFromCode(code string) (oursAbsent, theirsAbsent, known bool) {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "UU", "AA":
		return false, false, true
	case "DU", "UA":
		return true, false, true
	case "UD", "AU":
		return false, true, true
	case "DD":
		return true, true, true
	default:
		return false, false, false
	}
}

func conflictMetaForFile(vm ViewModel, f model.FileChange) *model.ConflictDiff {
	if vm.CurrentDiff != nil && vm.CurrentDiff.Path == f.Path && vm.CurrentDiff.Conflict != nil {
		return vm.CurrentDiff.Conflict
	}
	code := f.ConflictCode
	if code == "" {
		if _, _, ok := conflictAbsenceFromCode(f.Status); ok {
			code = f.Status
		}
	}
	oursAbsent, theirsAbsent, _ := conflictAbsenceFromCode(code)
	return &model.ConflictDiff{
		Code: code,
		Ours: model.ConflictSide{
			Label:    cmp.Or(vm.OperationState.OursLabel, "Ours"),
			Absent:   oursAbsent,
			IsBinary: f.IsBinary,
		},
		Theirs: model.ConflictSide{
			Label:    cmp.Or(vm.OperationState.TheirsLabel, "Theirs"),
			Absent:   theirsAbsent,
			IsBinary: f.IsBinary,
		},
		WorkingMarkers: -1,
		SummaryOnly:    true,
	}
}

func resolveConflictData(vm ViewModel, diff *model.FileDiff) *model.ConflictDiff {
	if diff != nil && diff.Conflict != nil {
		return diff.Conflict
	}
	// Fallback when a synthetic/legacy FileDiff lacks ConflictDiff metadata.
	code := ""
	isBin := diff != nil && diff.IsBinary
	for _, ch := range vm.Changes {
		if diff != nil && ch.Path == diff.Path {
			if ch.ConflictCode != "" {
				code = ch.ConflictCode
			} else if _, _, ok := conflictAbsenceFromCode(ch.Status); ok {
				code = ch.Status
			}
			if ch.IsBinary {
				isBin = true
			}
			break
		}
	}
	if code == "" && diff != nil {
		if _, _, ok := conflictAbsenceFromCode(diff.Status); ok {
			code = diff.Status
		}
	}
	oursAbsent, theirsAbsent, _ := conflictAbsenceFromCode(code)
	return &model.ConflictDiff{
		Code: code,
		Ours: model.ConflictSide{
			Label:    cmp.Or(vm.OperationState.OursLabel, "Ours"),
			Absent:   oursAbsent,
			IsBinary: isBin,
		},
		Theirs: model.ConflictSide{
			Label:    cmp.Or(vm.OperationState.TheirsLabel, "Theirs"),
			Absent:   theirsAbsent,
			IsBinary: isBin,
		},
		WorkingMarkers: -1,
		SummaryOnly:    true,
		TooLarge:       diff != nil && diff.TooLarge,
	}
}

func conflictHumanLabel(c *model.ConflictDiff) string {
	if c == nil {
		return "Unresolved conflict"
	}
	if c.Ours.IsBinary || c.Theirs.IsBinary {
		return "Binary conflict"
	}
	switch strings.ToUpper(c.Code) {
	case "UU":
		return "Both modified"
	case "AA":
		return "Both added"
	case "DU":
		return "Deleted by us / Modified by them"
	case "UD":
		return "Modified by us / Deleted by them"
	case "DD":
		return "Both deleted"
	case "AU":
		return "Added by us / Absent in theirs"
	case "UA":
		return "Absent in ours / Added by them"
	default:
		return "Unresolved conflict"
	}
}

func conflictSideMeta(vm ViewModel, c *model.ConflictDiff, ours bool) (title, label, shortSHA, actionText, consequence string, isDelete bool) {
	var side model.ConflictSide
	if ours {
		title = "Ours"
		side = c.Ours
		label = cmp.Or(vm.OperationState.OursLabel, side.Label, "Current (Stage 2)")
	} else {
		title = "Theirs"
		side = c.Theirs
		label = cmp.Or(vm.OperationState.TheirsLabel, side.Label, "Incoming (Stage 3)")
	}
	shortSHA = side.ShortSHA
	codeOursAbsent, codeTheirsAbsent, codeKnown := conflictAbsenceFromCode(c.Code)
	oursAbsent := c.Ours.Absent || (codeKnown && codeOursAbsent)
	theirsAbsent := c.Theirs.Absent || (codeKnown && codeTheirsAbsent)
	sideAbsent, otherAbsent := oursAbsent, theirsAbsent
	if !ours {
		sideAbsent, otherAbsent = theirsAbsent, oursAbsent
	}
	presenceKnown := codeKnown || c.Ours.Absent || c.Theirs.Absent ||
		c.Ours.BlobOID != "" || c.Theirs.BlobOID != "" ||
		c.Ours.ShortSHA != "" || c.Theirs.ShortSHA != "" ||
		len(c.Rows) > 0
	if sideAbsent {
		isDelete = true
		actionText = "Delete file…"
		consequence = "Delete file from working tree and stage removal."
		return
	}
	if otherAbsent {
		actionText = "Keep modified…"
		consequence = fmt.Sprintf("Keep %s version (%s) and stage file.", strings.ToLower(title), label)
		return
	}
	actionText = "Use " + title + "…"
	if !presenceKnown {
		isDelete = true
		consequence = fmt.Sprintf("Resolve using %s and stage. Stage metadata is unavailable; if %s is absent in the index, the file will be deleted.", title, title)
		return
	}
	if n := len(c.Regions); n > 0 {
		regionWord := "regions"
		if n == 1 {
			regionWord = "region"
		}
		consequence = fmt.Sprintf("Replace entire file (all %d conflict %s) with %s and stage. Any manual edits in the working tree will be overwritten.", n, regionWord, title)
	} else {
		consequence = fmt.Sprintf("Replace entire file with %s and stage. Any manual edits in the working tree will be overwritten.", title)
	}
	return
}

func conflictCompareView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, read func() *ViewModel, splits *SplitState) {
	c := resolveConflictData(vm, diff)
	isBinary := c.Ours.IsBinary || c.Theirs.IsBinary || diff.IsBinary
	canShow2Way := !c.SummaryOnly && !isBinary && len(c.Rows) > 0

	modeSig := ui.NewSignal("2way")
	activeRegion := ui.NewSignal(0)
	scrollRow := ui.NewSignal(0)
	expandedGaps := ui.NewSignalFunc(map[int]bool{}, maps.Equal)
	if splits != nil {
		if splits.conflictMode != nil {
			modeSig = splits.conflictMode
		}
		if splits.conflictActiveRegion != nil {
			activeRegion = splits.conflictActiveRegion
		}
		if splits.conflictScrollRow != nil {
			scrollRow = splits.conflictScrollRow
		}
		if splits.conflictExpandedGaps != nil {
			expandedGaps = splits.conflictExpandedGaps
		}
	}

	effectiveMode := func() string {
		if !canShow2Way {
			return "summary"
		}
		if modeSig.Get() == "summary" {
			return "summary"
		}
		return "2way"
	}

	latestVM := func() ViewModel {
		if read != nil {
			if cur := read(); cur != nil {
				return *cur
			}
		}
		return vm
	}
	writeBlocked := func() bool {
		cur := latestVM()
		return changesWriteBlocked(&cur)
	}
	confirmDisabled := func() bool {
		return writeBlocked() || !canConfirmConflict(splits)
	}

	hoverVerdict := ui.NewSignal("") // "", "ours", "theirs"
	var scrollToRegion func(regionIdx int)

	stepRegion := func(delta int) {
		n := len(c.Regions)
		if n == 0 {
			return
		}
		cur := activeRegion.Peek()
		next := (cur + delta + n) % n
		activeRegion.Set(next)
		if scrollToRegion != nil {
			scrollToRegion(c.Regions[next].Index)
		}
	}
	if splits != nil {
		splits.conflictStepGen++
		gen := splits.conflictStepGen
		splits.conflictStepRegion = stepRegion
		ui.OnCleanup(func() {
			if splits.conflictStepGen == gen {
				splits.conflictStepRegion = nil
			}
		})
	}

	requestSideResolve := func(ours bool) {
		hoverVerdict.Set("")
		curVM := latestVM()
		title, label, sha, actionText, consequence, isDel := conflictSideMeta(curVM, c, ours)
		res := model.ConflictOurs
		if !ours {
			res = model.ConflictTheirs
		}
		meta := label
		if sha != "" {
			meta = fmt.Sprintf("%s · %s", label, sha)
		}
		confirmBtn := strings.TrimSuffix(actionText, "…")
		openResolveConfirm(curVM, act, splits, conflictConfirmDialog{
			Title:       fmt.Sprintf("%s?", confirmBtn),
			TargetLabel: diff.Path,
			TargetMeta:  fmt.Sprintf("%s — %s", title, meta),
			Consequence: consequence,
			ConfirmText: confirmBtn,
			Danger:      isDel,
			FilePath:    diff.Path,
			Resolution:  res,
			Guard:       captureConflictGuard(curVM, diff.Path, c),
		})
	}

	// Row 1: 32px conflict file header (code badge + path breadcrumb + 2-Way | Summary toggle).
	ui.Row().Style(
		s.Width(s.Fill), s.Height(theme.SubHeaderHeight), s.Padding(0, 10), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ConflictCodeBadge(p, cmp.Or(c.Code, diff.Status), isBinary).Tooltip(conflictHumanLabel(c))
		diffBreadcrumb(p, diff.OldPath, diff.Path, act)
		conflictModeToggle(p, effectiveMode, canShow2Way, c, isBinary, func(next string) {
			modeSig.Set(next)
		})
	})

	// Row 2: 34px responsive neutral file resolution strip.
	// Always keeps executable primary resolution controls strictly inside the pane width (960px, 1280px, 1600px+).
	canResolveAction := act.ResolveConflict != nil || act.StageFile != nil
	hasEditor := vm.externalApps().Editor != "" && (act.OpenFileExternal != nil || act.OpenExternal != nil)
	editorTitle := "Open in " + vm.editorLabel()
	openInEditor := func() {
		if act.OpenFileExternal != nil {
			act.OpenFileExternal(diff.Path)
		} else if act.OpenExternal != nil {
			act.OpenExternal(workspace.ToolEditor)
		}
	}
	markerHint := "Markers unverified"
	markerShort := "!"
	markerTip := "Working file is missing, binary, or too large to verify conflict markers"
	stageConsequence := "Stage the current working copy as resolved even though conflict markers could not be verified."
	if c.WorkingMarkers > 0 {
		blockWord := "blocks"
		if c.WorkingMarkers == 1 {
			blockWord = "block"
		}
		markerHint = fmt.Sprintf("%d marker %s remaining", c.WorkingMarkers, blockWord)
		markerShort = fmt.Sprintf("!%d", c.WorkingMarkers)
		markerTip = fmt.Sprintf("%d conflict marker %s detected in the working file. Remove markers in your editor before marking resolved.", c.WorkingMarkers, blockWord)
		stageConsequence = fmt.Sprintf("Stage working copy even though %d conflict marker %s were detected on disk.", c.WorkingMarkers, blockWord)
	}
	openStageWithMarkers := func() {
		curVM := latestVM()
		openResolveConfirm(curVM, act, splits, conflictConfirmDialog{
			Title:       "Stage File with Markers?",
			TargetLabel: diff.Path,
			TargetMeta:  markerHint,
			Consequence: stageConsequence,
			ConfirmText: "Stage Anyway",
			Danger:      true,
			FilePath:    diff.Path,
			Resolution:  model.ConflictMarkResolved,
			Guard:       captureConflictGuard(curVM, diff.Path, c),
		})
	}
	doCleanMarkResolved := func() {
		if act.ResolveConflict != nil {
			act.ResolveConflict(diff.Path, model.ConflictMarkResolved)
		} else if act.StageFile != nil {
			act.StageFile(diff.Path)
		}
	}

	paneW := ui.NewMemo(func() float32 { return conflictPaneWidth(splits) })
	fontScale := max(float32(1), p.FontBody/13.0)
	ui.Row().Style(
		s.Width(s.Fill), s.Height(max(float32(34), p.SearchHeight+10)), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline), s.Overflow(s.Clip),
	).Children(func() {
		// Font-scaled responsive tiers:
		// Tier 0 (<285): ultra-compact (e.g. 960x600 at UIFontSize=18) -> fold Stage with markers… + Editor into ⋯
		// Tier 1 (285..429): narrow (e.g. 960x600 default, 1280x600 at UIFontSize=18) -> primary executable + ⋯
		// Tier 2 (430..599): medium (e.g. 1280x600 default) -> Region 1/N + [↗] + Mark Resolved + Stage with markers…
		// Tier 3 (>=600): wide -> full humanLabel + Open in <Editor> + full hint + buttons
		ui.DynamicOn(func() uint8 {
			w := paneW.Get()
			if w <= 0 {
				return 3
			}
			ew := w / fontScale
			switch {
			case ew < 285:
				return 0
			case ew < 430:
				return 1
			case ew < 600:
				return 2
			default:
				return 3
			}
		}, func(tier uint8) {
			if tier == 3 {
				ui.Text(conflictHumanLabel(c)).TooltipTruncated().Style(
					s.MinWidth(0), s.Shrink(1), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"),
				)
			}

			if n := len(c.Regions); n > 0 {
				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						idx := min(max(0, activeRegion.Get()), n-1)
						if tier <= 1 {
							return fmt.Sprintf("%d/%d", idx+1, n)
						}
						return fmt.Sprintf("Region %d/%d", idx+1, n)
					}).Style(
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(p.TextPrimary), s.SingleLine(true),
					)
					ui.Row().Style(s.Align(s.Center), s.Radius(theme.RadiusSm), s.Background(p.BgControl),
						s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Overflow(s.Clip)).Children(func() {
						MiniAction(p, "", "Previous conflict region (⌥↑)", false, func() { stepRegion(-1) }, vecArrowUp).
							Disabled(func() bool { return effectiveMode() != "2way" })
						MiniAction(p, "", "Next conflict region (⌥↓)", false, func() { stepRegion(1) }, vecArrowDown).
							Disabled(func() bool { return effectiveMode() != "2way" })
					})
				})
			}

			ui.Spacer()

			if tier == 3 && hasEditor {
				openDiffInEditor(p, vm, diff.Path, act)
			} else if tier == 2 && hasEditor {
				MiniAction(p, "", editorTitle, false, openInEditor, vecExternal)
			}

			if c.WorkingMarkers == 0 {
				if tier >= 2 {
					ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
						vecCheck(p.HealthOK)
						ui.Text("No markers detected").Style(
							s.FontSize(p.FontCaption), s.TextColor(p.HealthOK), s.SingleLine(true),
						)
					})
				} else {
					ui.Row().Tooltip("No markers detected").Style(s.Align(s.Center), s.NoShrink(true)).Children(func() {
						vecCheck(p.HealthOK)
					})
				}
				actionButton(paletteConst(p), "Mark Resolved", func() ButtonVariant { return BtnPrimary }, func() bool {
					return writeBlocked() || !canResolveAction
				}, doCleanMarkResolved).Tooltip("No conflict markers detected — stage working copy as resolved")
				if tier <= 1 && hasEditor {
					if tier == 1 {
						MiniAction(p, "", editorTitle, false, openInEditor, vecExternal)
					} else {
						ui.ButtonBase().Label("More conflict actions").Tooltip("More conflict actions").
							Style(
								s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
								s.Radius(theme.RadiusSm), s.Background(s.Transparent), s.NoShrink(true),
								s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
							).
							Menu(func(m *ui.Menu) {
								m.Item(editorTitle).OnClick(openInEditor)
							}).
							Children(func() { vecMore(p.TextSecondary) })
					}
				}
				return
			}

			// WorkingMarkers != 0 (markers remain or unverified):
			if tier == 3 {
				ui.Text(markerHint).Style(
					s.FontSize(p.FontCaption), s.TextColor(p.Modified), s.SingleLine(true), s.NoShrink(true),
				)
			} else {
				Badge(p, markerShort, p.Modified, p.Modified.Alpha(0.14)).Tooltip(markerTip)
			}
			if tier >= 2 {
				actionButton(paletteConst(p), "Mark Resolved", func() ButtonVariant { return BtnSecondary }, func() bool {
					return true
				}, nil).Tooltip(markerTip)
			}
			if tier >= 1 {
				actionButton(paletteConst(p), "Stage with markers…", func() ButtonVariant { return BtnGhost }, func() bool {
					return confirmDisabled() || !canResolveAction
				}, openStageWithMarkers).Tooltip("Override Marker Guard after confirmation")
			}
			if tier <= 1 {
				ui.ButtonBase().Label("More conflict actions").Tooltip("More conflict actions").
					Style(
						s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
						s.Radius(theme.RadiusSm), s.Background(s.Transparent), s.NoShrink(true),
						s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
					).
					Menu(func(m *ui.Menu) {
						m.Item("Mark Resolved").Disabled(true).Tooltip(markerTip)
						if tier == 0 {
							m.Item("Stage with markers…").Danger().Disabled(confirmDisabled() || !canResolveAction).OnClick(openStageWithMarkers)
						}
						if hasEditor {
							m.Separator()
							m.Item(editorTitle).OnClick(openInEditor)
						}
					}).
					Children(func() { vecMore(p.TextSecondary) })
			}
		})
	})

	// Main Canvas: 2-Way or Summary (strictly NO 3-Way / Base column!).
	ui.DynamicOn(effectiveMode, func(mode string) {
		if mode == "summary" {
			conflictSummaryCanvas(p, latestVM, diff, c, act, confirmDisabled, hoverVerdict, requestSideResolve, paneW.Get)
			return
		}
		conflictTwoWayCanvas(p, latestVM, c, confirmDisabled, hoverVerdict, requestSideResolve, activeRegion, scrollRow, expandedGaps, paneW.Get, func(fn func(int)) {
			scrollToRegion = fn
		})
	})
}

func conflictPaneWidth(splits *SplitState) float32 {
	winW := ui.Current().Size().Get().Width
	if winW <= 0 {
		return 0
	}
	if splits == nil {
		return winW
	}
	avail := winW
	col1 := splits.Col1Visible.Get()
	col2 := splits.Col2Visible.Get()
	minRight := theme.MainStageMinWidth
	if col2 {
		minRight += theme.RepoNavMinWidth + 1
	}
	if col1 {
		wsW := max(theme.WorkspaceMinWidth, min(splits.WorkspaceWidth.Get(), avail-minRight-1))
		avail -= wsW + 1
	}
	if col2 {
		navW := max(theme.RepoNavMinWidth, min(splits.RepoNavWidth.Get(), avail-theme.MainStageMinWidth-1))
		avail -= navW + 1
	}
	chgW := max(theme.ChangesMinWidth, min(splits.ChangesWidth.Get(), avail-theme.DiffMinWidth-1))
	avail -= chgW + 1
	return max(0, avail)
}

func conflictModeToggle(p theme.Palette, effectiveMode func() string, canShow2Way bool, c *model.ConflictDiff, isBinary bool, onSelect func(string)) {
	disabledTip := "2-Way side-by-side comparison"
	if !canShow2Way {
		switch {
		case isBinary:
			disabledTip = "2-Way unavailable for binary files"
		case c.Ours.Absent && c.Theirs.Absent:
			disabledTip = "2-Way unavailable when both sides are deleted"
		case c.TooLarge:
			disabledTip = "2-Way unavailable while file exceeds size limit"
		default:
			disabledTip = "2-Way unavailable for this conflict"
		}
	}
	ui.Row().Style(
		s.Padding(2), s.Gap(2), s.Align(s.Center), s.NoShrink(true),
		s.Radius(theme.RadiusMd), s.Background(p.BgInput),
		s.BorderWidth(1), s.BorderColor(p.BorderHairline),
	).Children(func() {
		segBtn := func(id, label, tip string, disabled bool) {
			active := func() bool { return effectiveMode() == id }
			btn := ui.ButtonBase().Label(label).Tooltip(tip).AccessSelected(active).Disabled(disabled).
				OnClick(func() {
					if !disabled {
						onSelect(id)
					}
				}).
				Style(
					s.Height(20), s.Padding(0, 8), s.Align(s.Center), s.Justify(s.Center),
					s.Radius(theme.RadiusSm), s.NoShrink(true), controlTransition(),
					s.Dynamic(func() s.Attr {
						if disabled {
							return s.Of(s.Background(s.Transparent), s.TextColor(p.TextMuted), s.Cursor(s.CursorDefault), s.Opacity(0.5))
						}
						if active() {
							return s.Of(s.Background(p.BgControl), s.TextColor(p.TextPrimary), s.FontWeight(s.Semibold),
								s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Cursor(s.CursorPointer))
						}
						return s.Of(s.Background(s.Transparent), s.TextColor(p.TextSecondary), s.FontWeight(s.Medium),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover), s.TextColor(p.TextPrimary)))
					}),
				)
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(p.FontCaption), s.SingleLine(true))
			})
		}
		segBtn("2way", "2-Way", disabledTip, !canShow2Way)
		segBtn("summary", "Summary", "Compact conflict summary and quick decision", false)
	})
}

func conflictHeaderIsStacked(p theme.Palette, c *model.ConflictDiff, readVM func() ViewModel, paneW float32) bool {
	if paneW <= 0 {
		return false
	}
	fontScale := max(float32(1), p.FontBody/13.0)
	colW := (paneW - conflictBridgeWidth - 10) / 2
	effColW := colW / fontScale
	if effColW < 185 {
		return true
	}
	vm := readVM()
	_, _, _, oursAct, _, _ := conflictSideMeta(vm, c, true)
	_, _, _, theirsAct, _, _ := conflictSideMeta(vm, c, false)
	if (len(oursAct) > 12 || len(theirsAct) > 12) && effColW < 215 {
		return true
	}
	return false
}

func conflictHeaderHeight(p theme.Palette, stacked bool) float32 {
	if !stacked {
		return max(float32(conflictColumnHeaderH), p.FontBody+p.FontCaption+26)
	}
	return max(float32(conflictColumnHeaderH), p.FontBody+p.FontCaption+30)
}

func conflictColumnHeader(p theme.Palette, readVM func() ViewModel, c *model.ConflictDiff, ours bool, resolveDisabled func() bool, hoverVerdict *ui.Signal[string], onResolve func(bool), paneW func() float32, stacked func() bool) {
	initVM := readVM()
	title, _, shortSHA, actionText, _, isDelete := conflictSideMeta(initVM, c, ours)
	accent := p.SynType
	verdictKey := "ours"
	if !ours {
		accent = p.SynFunction
		verdictKey = "theirs"
	}
	side := c.Ours
	if !ours {
		side = c.Theirs
	}
	liveLabel := func() string {
		_, lbl, _, _, _, _ := conflictSideMeta(readVM(), c, ours)
		return lbl
	}
	fontScale := max(float32(1), p.FontBody/13.0)
	effColW := func() float32 {
		w := paneW()
		if w <= 0 {
			return 0
		}
		return ((w - conflictBridgeWidth - 10) / 2) / fontScale
	}
	showInlineMeta := ui.NewMemo(func() bool {
		ecw := effColW()
		return ecw == 0 || ecw >= 225
	})

	btnBg := p.BgCanvas.Mix(accent, 0.08)
	btnBorder := accent.Alpha(0.30)
	btnHoverBg := p.BgCanvas.Mix(accent, 0.18)
	btnFg := p.TextPrimary
	if isDelete {
		btnBg = s.Transparent
		btnBorder = p.Removed.Alpha(0.35)
		btnHoverBg = p.RemovedBg
		btnFg = p.Removed
	}
	renderActionBtn := func(compact bool) {
		btnH := max(float32(22), p.FontCaption+10)
		padX := float32(9)
		if compact {
			btnH = max(float32(22), p.FontCaption+8)
			padX = 6
		}
		ui.ButtonBase().Label(actionText).Tooltip(func() string {
			return fmt.Sprintf("%s (%s)", strings.TrimSuffix(actionText, "…"), liveLabel())
		}).
			Disabled(resolveDisabled).
			OnHover(func(in bool) {
				if in {
					hoverVerdict.Set(verdictKey)
				} else if hoverVerdict.Peek() == verdictKey {
					hoverVerdict.Set("")
				}
			}).
			OnClick(func() { onResolve(ours) }).
			Style(
				s.Height(btnH), s.Padding(0, padX),
				s.Align(s.Center), s.Justify(s.Center),
				s.Radius(theme.RadiusMd), s.BorderWidth(1), s.NoShrink(true),
				s.Background(btnBg), s.BorderColor(btnBorder), s.TextColor(btnFg),
				s.FontSize(p.FontCaption), s.FontWeight(s.Semibold),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(btnHoverBg), s.BorderColor(accent)),
				s.Pressed(s.Background(p.BgPressed)),
				controlTransition(),
			).
			Children(func() {
				ui.Text(actionText).Style(s.SingleLine(true))
			})
	}
	titleTip := func() string {
		if shortSHA != "" {
			return fmt.Sprintf("%s · %s · %s", title, shortSHA, liveLabel())
		}
		return fmt.Sprintf("%s · %s", title, liveLabel())
	}

	ui.DynamicOn(stacked, func(isStacked bool) {
		hdrH := conflictHeaderHeight(p, isStacked)
		commonBg := s.Dynamic(func() s.Attr {
			tint := float32(0.06)
			if hoverVerdict.Get() == verdictKey {
				tint = 0.09
			}
			return s.Background(p.BgPane.Mix(accent, tint))
		})
		rails := func() {
			ui.Box().IgnoreInput(true).Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(2),
				s.Background(accent),
			)
			ui.Box().IgnoreInput(true).Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(2),
				s.Background(func() s.Color {
					if hoverVerdict.Get() == verdictKey {
						return accent
					}
					return s.Transparent
				}),
			)
		}

		if isStacked {
			// Stacked 2-row header: Row 1 gives full column width to Ours/Theirs title (zero clipping/ellipsis);
			// Row 2 hosts the action button cleanly with zero horizontal overlap.
			ui.Column().Style(
				s.Width(s.Fill), s.Height(hdrH), s.Padding(4, 8), s.Gap(4),
				s.Justify(s.Center), s.NoShrink(true), s.Overflow(s.Clip),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderStrong), commonBg,
			).Children(func() {
				rails()
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					ui.Text(title).Tooltip(titleTip).Style(
						s.FontSize(p.FontBody), s.FontWeight(s.Semibold), s.TextColor(accent),
						s.SingleLine(true), s.NoShrink(true),
					)
					ui.Text(liveLabel).Tooltip(liveLabel).Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.Ellipsis("…"),
					)
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Overflow(s.Clip)).Children(func() {
					renderActionBtn(true)
				})
			})
			return
		}

		ui.Row().Style(
			s.Width(s.Fill), s.Height(hdrH), s.Padding(0, 12), s.Gap(6),
			s.Align(s.Center), s.NoShrink(true), s.Overflow(s.Clip),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderStrong), commonBg,
		).Children(func() {
			rails()
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Shrink(1), s.Gap(3), s.Overflow(s.Clip)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					ui.Text(title).Tooltip(titleTip).Style(
						s.FontSize(p.FontBody), s.FontWeight(s.Semibold), s.TextColor(accent),
						s.SingleLine(true), s.NoShrink(true),
					)
					ui.DynamicOn(showInlineMeta.Get, func(show bool) {
						if !show {
							return
						}
						if side.Absent {
							Badge(p, "Deleted", p.Removed, p.RemovedBg)
						} else if shortSHA != "" {
							ui.Text("· "+shortSHA).Style(
								s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
								s.SingleLine(true), s.NoShrink(true),
							)
						}
						if side.NoTrailingNewline && c.Ours.NoTrailingNewline != c.Theirs.NoTrailingNewline {
							Badge(p, "no EOF newline", p.Modified, p.Modified.Alpha(0.14))
						}
					})
				})
				ui.Text(liveLabel).Tooltip(liveLabel).Style(
					s.Width(s.Fill), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			renderActionBtn(false)
		})
	})
}

func conflictHeaderPair(p theme.Palette, readVM func() ViewModel, c *model.ConflictDiff, resolveDisabled func() bool, hoverVerdict *ui.Signal[string], onResolve func(bool), withMinimapSpacer bool, paneW func() float32) {
	stacked := ui.NewMemo(func() bool {
		return conflictHeaderIsStacked(p, c, readVM, paneW())
	})
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(func() s.Length { return s.Px(conflictHeaderHeight(p, stacked.Get())) }),
		s.NoShrink(true), s.Align(s.Stretch),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			conflictColumnHeader(p, readVM, c, true, resolveDisabled, hoverVerdict, onResolve, paneW, stacked.Get)
		})
		// 22px optical bridge header separator
		ui.Box().Style(
			s.Width(conflictBridgeWidth), s.Height(s.Fill), s.NoShrink(true),
			s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderStrong),
		).Draw(func(painter *ui.Painter, r ui.Rect) {
			midX := r.X + r.W/2
			painter.Line(midX, r.Y, midX, r.Y+r.H, 1, p.BorderStrong)
		})
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			conflictColumnHeader(p, readVM, c, false, resolveDisabled, hoverVerdict, onResolve, paneW, stacked.Get)
		})
		if withMinimapSpacer {
			ui.Box().Style(
				s.Width(10), s.Height(s.Fill), s.NoShrink(true),
				s.Background(p.BgPane), s.BorderWidth(0, 1, 1, 0), s.BorderColor(p.BorderHairline),
			)
		}
	})
}

func conflictTwoWayCanvas(
	p theme.Palette,
	readVM func() ViewModel,
	c *model.ConflictDiff,
	resolveDisabled func() bool,
	hoverVerdict *ui.Signal[string],
	onResolve func(bool),
	activeRegion *ui.Signal[int],
	scrollRow *ui.Signal[int],
	expandedGaps *ui.Signal[map[int]bool],
	paneW func() float32,
	bindScroll func(func(int)),
) {
	// One-sided deletion (DU/UD/AU/UA): render tombstone pane beside surviving highlighted source.
	if c.Ours.Absent != c.Theirs.Absent {
		conflictOneSidedCanvas(p, readVM, c, resolveDisabled, hoverVerdict, onResolve, scrollRow, paneW, bindScroll)
		return
	}

	layout := ui.NewMemoFunc(func() conflictDisplayLayout {
		return flattenConflictRows(c, expandedGaps.Get())
	}, func(a, b conflictDisplayLayout) bool {
		return slices.Equal(a.Rows, b.Rows) && a.MaxOursCols == b.MaxOursCols && a.MaxTheirsCols == b.MaxTheirsCols
	})

	oursScrollX := ui.NewSignal(float32(0))
	theirsScrollX := ui.NewSignal(float32(0))
	oursHScroll := ui.NewScrollState()
	theirsHScroll := ui.NewScrollState()
	listScroll := ui.NewScrollState()

	oursContentW := func() float32 {
		return p.GutterColWidth + 28 + float32(layout.Get().MaxOursCols+2)*p.DiffCharWidth
	}
	theirsContentW := func() float32 {
		return p.GutterColWidth + 28 + float32(layout.Get().MaxTheirsCols+2)*p.DiffCharWidth
	}

	ui.Column().Style(paneStyle...).Children(func() {
		conflictHeaderPair(p, readVM, c, resolveDisabled, hoverVerdict, onResolve, true, paneW)

		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Align(s.Stretch), s.Overflow(s.Clip)).Children(func() {
			var list *ui.ListElement[conflictFlatRow, int]

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
				// Main synchronized vertical list across Left | 22px Bridge | Right.
				list = ui.List(func() []conflictFlatRow {
					return layout.Get().Rows
				}, func(r conflictFlatRow) int {
					switch r.Kind {
					case conflictDisplayGap:
						return -r.GapID
					case conflictDisplayCollapse:
						return -1000000 - r.GapID
					default:
						return r.RowIndex + 1
					}
				}, func(fr conflictFlatRow, _ ui.ListRow) {
					if fr.Kind == conflictDisplayGap || fr.Kind == conflictDisplayCollapse {
						conflictGapRow(p, fr, expandedGaps)
						return
					}
					row := c.Rows[fr.RowIndex]
					isLast := fr.RowIndex == layout.Get().LastContentRow
					conflictAlignedRowView(p, c, row, fr.RegionStart, isLast, activeRegion, hoverVerdict, oursScrollX.Get, theirsScrollX.Get, oursContentW, theirsContentW)
				}).EstimatedRowHeight(p.DiffLineHeight).Overscan(8)
				list.TrackScroll(listScroll)
				list.Selectable().Focusable().FocusRing(false)
				list.Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))

				if start := scrollRow.Peek(); start > 0 && start < len(layout.Get().Rows) {
					list.ScrollTo(start, s.Start)
				}
				ui.OnCleanup(func() {
					if list != nil {
						start, _ := list.Visible()
						scrollRow.Set(start)
					}
				})

				bindScroll(func(regionIdx int) {
					if list == nil {
						return
					}
					if rowPos, ok := layout.Get().RegionFirstRow[regionIdx]; ok {
						list.ScrollTo(rowPos, s.Center)
						scrollRow.Set(rowPos)
					}
				})

				// Independent per-column horizontal scrollbars.
				ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.BgCanvas)).Children(func() {
					conflictColumnHScroll(p, "Ours horizontal scroll", oursHScroll, oursScrollX, oursContentW)
					ui.Box().Style(s.Width(conflictBridgeWidth), s.NoShrink(true))
					conflictColumnHScroll(p, "Theirs horizontal scroll", theirsHScroll, theirsScrollX, theirsContentW)
				})
			})

			// 10px overview minimap on right edge with clickable amber conflict region ticks.
			conflictOverviewMinimap(p, c, layout.Get, listScroll, func(rowIdx int) {
				if list == nil {
					return
				}
				list.ScrollTo(rowIdx, s.Center)
				scrollRow.Set(rowIdx)
				rows := layout.Get().Rows
				if rowIdx >= 0 && rowIdx < len(rows) && rows[rowIdx].RegionIndex > 0 {
					activeRegion.Set(rows[rowIdx].RegionIndex - 1)
				}
			})
		})
	})
}

func conflictColumnHScroll(p theme.Palette, label string, scroll *ui.ScrollState, xSig *ui.Signal[float32], contentW func() float32) {
	ui.Watch(scroll.X, func(x, _ float32) {
		if x != xSig.Peek() {
			xSig.Set(x)
		}
	})
	ui.ScrollView().Label(label).
		Style(
			s.Grow(1), s.MinWidth(0),
			s.Height(func() float32 {
				if scroll.MaxX() > 0.5 {
					return 10
				}
				return 0
			}),
			s.NoShrink(true), s.Overflow(s.ScrollX), s.Background(p.BgCanvas),
		).
		ScrollbarAxes(true, false).
		KeepScrollbars(true).
		TrackScroll(scroll).
		Children(func() {
			ui.Box().Style(s.Width(contentW), s.Height(1), s.NoShrink(true))
		})
}

func conflictGapRow(p theme.Palette, fr conflictFlatRow, expandedGaps *ui.Signal[map[int]bool]) {
	collapse := fr.Kind == conflictDisplayCollapse
	label := fmt.Sprintf("⋮ Show %d unchanged lines", fr.GapCount)
	tip := "Expand hidden unchanged context lines"
	if collapse {
		label = fmt.Sprintf("⌃ Collapse %d unchanged lines", fr.GapCount)
		tip = "Collapse expanded unchanged context lines"
	}
	ui.ButtonBase().Unselectable().Label(label).Tooltip(tip).
		OnClick(func() {
			next := maps.Clone(expandedGaps.Peek())
			if next == nil {
				next = map[int]bool{}
			}
			if collapse {
				delete(next, fr.GapID)
			} else {
				next[fr.GapID] = true
			}
			expandedGaps.Set(next)
		}).
		Style(
			s.Width(s.Fill), s.Height(24), s.Padding(0, 12), s.Gap(6),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.BgPane), s.BorderWidth(1, 0, 1, 0), s.BorderColor(p.BorderHairline),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		).
		Children(func() {
			ui.Text(label).Style(
				s.Font(theme.FontMono), s.FontSize(min(11.5, p.FontCaption)),
				s.TextColor(p.TextMuted), s.SingleLine(true),
			)
		})
}

func conflictAlignedRowView(
	p theme.Palette,
	c *model.ConflictDiff,
	row model.ConflictAlignedRow,
	regionStart bool,
	isLast bool,
	activeRegion *ui.Signal[int],
	hoverVerdict *ui.Signal[string],
	oursX, theirsX func() float32,
	oursW, theirsW func() float32,
) {
	isConflict := row.Kind == "conflict"
	eofDiff := isLast && c.Ours.NoTrailingNewline != c.Theirs.NoTrailingNewline

	ui.Row().Style(s.Width(s.Fill), s.Height(p.DiffLineHeight), s.Align(s.Stretch), s.Overflow(s.Clip)).Children(func() {
		// Left (Ours) cell
		conflictCodeCell(p, row.Ours, isConflict, true, eofDiff && c.Ours.NoTrailingNewline, hoverVerdict, oursX, oursW)

		// Center 22px numbered optical bridge (NO arrows!)
		bridge := ui.Box().IgnoreInput(true).Style(
			s.Width(conflictBridgeWidth), s.Height(s.Fill), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color {
				if isConflict {
					return p.BgCanvas.Mix(p.HealthWarn, 0.07)
				}
				return p.BgCanvas
			}),
		).Draw(func(painter *ui.Painter, r ui.Rect) {
			midX := r.X + r.W/2
			col := p.BorderStrong
			if isConflict {
				col = p.HealthWarn.Alpha(0.32)
			}
			painter.Line(midX, r.Y, midX, r.Y+r.H, 1, col)
		})
		if regionStart && row.RegionIndex > 0 {
			regIdx := row.RegionIndex
			bridge.Children(func() {
				ui.Box().Style(
					s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
					s.Dynamic(func() s.Attr {
						if activeRegion.Get() == regIdx-1 {
							return s.Of(s.Background(p.HealthWarn), s.TextColor(s.Hex("#111215")))
						}
						return s.Of(s.Background(p.BgPane.Mix(p.HealthWarn, 0.22)), s.TextColor(p.Modified),
							s.BorderWidth(1), s.BorderColor(p.HealthWarn.Alpha(0.30)))
					}),
				).Children(func() {
					ui.Text(fmt.Sprint(regIdx)).Style(
						s.Font(theme.FontMono), s.FontSize(9.5), s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"), s.SingleLine(true),
					)
				})
			})
		}

		// Right (Theirs) cell
		conflictCodeCell(p, row.Theirs, isConflict, false, eofDiff && c.Theirs.NoTrailingNewline, hoverVerdict, theirsX, theirsW)
	})
}

func conflictCodeCell(
	p theme.Palette,
	cell *model.ConflictCell,
	isConflict bool,
	ours bool,
	showNoEOF bool,
	hoverVerdict *ui.Signal[string],
	scrollX func() float32,
	contentW func() float32,
) {
	accent := p.SynType
	verdictKey := "ours"
	if !ours {
		accent = p.SynFunction
		verdictKey = "theirs"
	}

	spacer := cell == nil || cell.Spacer
	rowBg := p.BgCanvas
	if spacer {
		rowBg = p.BgPane
	} else if isConflict {
		rowBg = p.BgCanvas.Mix(accent, 0.04)
	}

	gutterText := "·"
	if !spacer && cell.LineNum > 0 {
		gutterText = fmt.Sprint(cell.LineNum)
	}

	hatchCol := s.RGBA(255, 255, 255, 0.05)
	if !p.Dark {
		hatchCol = s.RGBA(15, 23, 42, 0.055)
	}

	cellBox := ui.Row().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center),
		s.Background(rowBg), s.Overflow(s.Clip),
	)
	if spacer {
		cellBox.Draw(func(painter *ui.Painter, r ui.Rect) {
			step := float32(7)
			for x := r.X - r.H; x < r.X+r.W; x += step {
				painter.Line(x, r.Y+r.H, x+r.H, r.Y, 1, hatchCol)
			}
		})
	}
	cellBox.Children(func() {
		// Hover Verdict Preview continuous 2px rail on hovered column only.
		ui.Box().IgnoreInput(true).Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(2),
			s.Background(func() s.Color {
				if hoverVerdict.Get() == verdictKey {
					return accent
				}
				if isConflict && !spacer {
					return accent
				}
				return s.Transparent
			}),
		)

		// Fixed line-number gutter
		ui.Row().Unselectable().Style(
			s.Width(p.GutterColWidth), s.Height(s.Fill), s.Padding(0, 8, 0, 4),
			s.Align(s.Center), s.Justify(s.End), s.NoShrink(true),
			s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			fg := p.TextMuted
			if isConflict && !spacer {
				fg = p.TextSecondary
			}
			ui.Text(gutterText).Style(
				s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta),
				s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true),
			)
		})

		if spacer {
			return
		}

		// Horizontally scrolled code viewport
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.Row().Style(
				s.Height(s.Fill), s.Align(s.Center), s.Padding(0, 12, 0, 10), s.Gap(6),
				s.MinWidth(contentW),
				s.Left(func() float32 { return -scrollX() }),
			).Children(func() {
				spans := conflictCellSpans(p, cell, accent)
				ui.Spans(spans).Style(
					s.Font(theme.FontMono), s.FontSize(p.FontMono),
					s.FixedLineHeight(p.DiffLineHeight), s.TabSize(4), s.NoWrap(true), s.NoShrink(true),
				)
				if showNoEOF {
					Badge(p, "∅ no newline", p.Modified, p.Modified.Alpha(0.14))
				}
			})
		})
	})
}

func conflictCellSpans(p theme.Palette, cell *model.ConflictCell, accent s.Color) []ui.Span {
	if cell == nil || cell.Text == "" {
		return []ui.Span{{Text: " ", Style: s.TextColor(p.SynPlain)}}
	}
	wordBg := accent.Alpha(0.20)
	tokens := cell.Tokens
	if len(tokens) == 0 {
		tokens = []model.HighlightToken{{Text: cell.Text, Type: "plain"}}
	}
	if len(cell.WordSpans) == 0 {
		spans := make([]ui.Span, 0, len(tokens))
		for _, tok := range tokens {
			fg, italic := p.SyntaxStyle(tok.Type)
			attr := s.TextColor(fg)
			if italic {
				attr = s.Of(attr, s.Italic(true))
			}
			spans = append(spans, ui.Span{Text: tok.Text, Style: attr})
		}
		return spans
	}

	// Overlay byte-offset WordSpans onto syntax Tokens cleanly.
	var spans []ui.Span
	offset := 0
	wsIdx := 0
	for _, tok := range tokens {
		tokEnd := offset + len(tok.Text)
		fg, italic := p.SyntaxStyle(tok.Type)
		baseAttr := s.TextColor(fg)
		if italic {
			baseAttr = s.Of(baseAttr, s.Italic(true))
		}
		pos := offset
		for pos < tokEnd {
			for wsIdx < len(cell.WordSpans) && cell.WordSpans[wsIdx].End <= pos {
				wsIdx++
			}
			if wsIdx >= len(cell.WordSpans) || cell.WordSpans[wsIdx].Start >= tokEnd {
				spans = append(spans, ui.Span{Text: tok.Text[pos-offset:], Style: baseAttr})
				break
			}
			ws := cell.WordSpans[wsIdx]
			if ws.Start > pos {
				stop := min(ws.Start, tokEnd)
				spans = append(spans, ui.Span{Text: tok.Text[pos-offset : stop-offset], Style: baseAttr})
				pos = stop
			}
			if pos < tokEnd && ws.End > pos {
				stop := min(ws.End, tokEnd)
				spans = append(spans, ui.Span{
					Text:  tok.Text[pos-offset : stop-offset],
					Style: s.Of(baseAttr, s.Background(wordBg), s.Radius(2), s.FontWeight(s.Semibold)),
				})
				pos = stop
			}
		}
		offset = tokEnd
	}
	return spans
}

func conflictOneSidedCanvas(
	p theme.Palette,
	readVM func() ViewModel,
	c *model.ConflictDiff,
	resolveDisabled func() bool,
	hoverVerdict *ui.Signal[string],
	onResolve func(bool),
	scrollRow *ui.Signal[int],
	paneW func() float32,
	bindScroll func(func(int)),
) {
	oursAbsent := c.Ours.Absent
	survivingAccent := p.SynFunction
	if !oursAbsent {
		survivingAccent = p.SynType
	}
	survivingScrollX := ui.NewSignal(float32(0))
	survivingHScroll := ui.NewScrollState()
	maxCols := 0
	for i := range c.Rows {
		cell := c.Rows[i].Theirs
		if !oursAbsent {
			cell = c.Rows[i].Ours
		}
		if cell != nil {
			maxCols = max(maxCols, app.DiffDisplayCols(cell.Text))
		}
	}
	contentW := func() float32 { return p.GutterColWidth + 28 + float32(maxCols+2)*p.DiffCharWidth }

	renderTombstone := func(ours bool) {
		verdictKey := "ours"
		accent := p.SynType
		if !ours {
			verdictKey = "theirs"
			accent = p.SynFunction
		}
		hatchCol := s.RGBA(255, 255, 255, 0.04)
		if !p.Dark {
			hatchCol = s.RGBA(15, 23, 42, 0.045)
		}
		ui.Column().Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
			s.Padding(20), s.Gap(8), s.Background(p.BgPane), s.Overflow(s.Clip),
		).Draw(func(painter *ui.Painter, r ui.Rect) {
			step := float32(10)
			for x := r.X - r.H; x < r.X+r.W; x += step {
				painter.Line(x, r.Y+r.H, x+r.H, r.Y, 1, hatchCol)
			}
		}).Children(func() {
			ui.Box().IgnoreInput(true).Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(2),
				s.Background(func() s.Color {
					if hoverVerdict.Get() == verdictKey {
						return accent
					}
					return s.Transparent
				}),
			)
			ui.Column().Style(
				s.Padding(16, 20), s.Gap(6), s.Align(s.Center), s.Radius(theme.RadiusMd),
				s.Background(p.BgCanvas), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
			).Children(func() {
				Badge(p, "Deleted", p.Removed, p.RemovedBg)
				ui.Text("Absent in this version").Style(
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
				)
				ui.Text(conflictHumanLabel(c)).Style(
					s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary), s.TextAlign(s.Center),
				)
				ui.Text("Choose Delete file… to remove it, or Keep modified… on the opposite side.").Style(
					s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary), s.TextAlign(s.Center),
				)
			})
		})
	}

	type indexedRow struct {
		idx int
		row model.ConflictAlignedRow
	}
	indexed := make([]indexedRow, len(c.Rows))
	for i, r := range c.Rows {
		indexed[i] = indexedRow{idx: i, row: r}
	}

	renderSurviving := func(ours bool) {
		var list *ui.ListElement[indexedRow, int]
		listScroll := ui.NewScrollState()
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			list = ui.List(func() []indexedRow { return indexed }, func(r indexedRow) int {
				return r.idx
			}, func(r indexedRow, _ ui.ListRow) {
				cell := r.row.Theirs
				if ours {
					cell = r.row.Ours
				}
				conflictCodeCell(p, cell, true, ours, false, hoverVerdict, survivingScrollX.Get, contentW)
			}).EstimatedRowHeight(p.DiffLineHeight).Overscan(8)
			list.TrackScroll(listScroll)
			list.Selectable().Focusable().FocusRing(false)
			list.Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
			if start := scrollRow.Peek(); start > 0 && start < len(indexed) {
				list.ScrollTo(start, s.Start)
			}
			ui.OnCleanup(func() {
				if list != nil {
					start, _ := list.Visible()
					scrollRow.Set(start)
				}
			})
			bindScroll(func(_ int) {
				if list != nil {
					list.ScrollTo(0, s.Start)
					scrollRow.Set(0)
				}
			})
			conflictColumnHScroll(p, "Surviving side scroll", survivingHScroll, survivingScrollX, contentW)
		})
	}

	ui.Column().Style(paneStyle...).Children(func() {
		conflictHeaderPair(p, readVM, c, resolveDisabled, hoverVerdict, onResolve, false, paneW)
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Align(s.Stretch)).Children(func() {
			if oursAbsent {
				renderTombstone(true)
			} else {
				renderSurviving(true)
			}
			ui.Box().IgnoreInput(true).Style(
				s.Width(conflictBridgeWidth), s.Height(s.Fill), s.NoShrink(true),
				s.Background(p.BgCanvas.Mix(survivingAccent, 0.04)),
			).Draw(func(painter *ui.Painter, r ui.Rect) {
				midX := r.X + r.W/2
				painter.Line(midX, r.Y, midX, r.Y+r.H, 1, p.HealthWarn.Alpha(0.32))
			})
			if oursAbsent {
				renderSurviving(false)
			} else {
				renderTombstone(false)
			}
		})
	})
}

func conflictOverviewMinimap(p theme.Palette, c *model.ConflictDiff, layoutFn func() conflictDisplayLayout, scroll *ui.ScrollState, jump func(int)) {
	var rail ui.Element
	rail = ui.Box().Label("Conflict overview").Tooltip("Click to jump to conflict region").
		Style(
			s.Width(10), s.Height(s.Fill), s.NoShrink(true), s.Background(p.BgPane),
			s.BorderWidth(0, 0, 0, 1), s.BorderColor(p.BorderHairline), s.Cursor(s.CursorPointer),
		).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			rows := layoutFn().Rows
			n := len(rows)
			if n == 0 || r.H <= 0 {
				return
			}
			for i, fr := range rows {
				if fr.Kind != conflictDisplayRow || fr.RegionIndex == 0 {
					continue
				}
				y := r.Y + min(max(0, r.H-2), float32(i)*r.H/float32(n))
				tickH := max(float32(2), r.H/float32(n))
				painter.Fill(ui.Rect{X: r.X + 1, Y: y, W: r.W - 2, H: tickH}, p.HealthWarn.Alpha(0.85), 1)
			}
			if maxY := scroll.MaxY(); maxY > 0 {
				frac := scroll.Y() / maxY
				thumbH := max(float32(16), r.H*0.14)
				thumbY := r.Y + frac*(r.H-thumbH)
				painter.Fill(ui.Rect{X: r.X, Y: thumbY, W: r.W, H: thumbH}, p.TextSecondary.Alpha(0.16), 0)
			}
		}).
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind != ui.PointerPress || ev.Button != 0 {
				return
			}
			rows := layoutFn().Rows
			h := rail.Bounds().H
			if len(rows) == 0 || h <= 0 {
				return
			}
			ratio := float64(ev.Y) / float64(h)
			idx := int(math.Floor(ratio * float64(len(rows))))
			idx = max(0, min(len(rows)-1, idx))
			jump(idx)
		})
	if scroll != nil {
		ui.Watch(func() [2]float32 { return [2]float32{scroll.Y(), scroll.MaxY()} }, func(_, _ [2]float32) {
			rail.Repaint()
		})
	}
}

func conflictSummaryCanvas(
	p theme.Palette,
	readVM func() ViewModel,
	diff *model.FileDiff,
	c *model.ConflictDiff,
	act Actions,
	resolveDisabled func() bool,
	hoverVerdict *ui.Signal[string],
	onResolve func(bool),
	paneW func() float32,
) {
	ui.Column().Style(paneStyle...).Children(func() {
		// Reuse exact same 57px Left/Right column headers and horizontally aligned action buttons!
		conflictHeaderPair(p, readVM, c, resolveDisabled, hoverVerdict, onResolve, false, paneW)

		ui.ScrollView().Style(paneStyle...).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
					conflictSummaryColumn(p, readVM, c, true, hoverVerdict)
					ui.Box().IgnoreInput(true).Style(s.Width(conflictBridgeWidth), s.NoShrink(true), s.Background(p.BgCanvas)).
						Draw(func(painter *ui.Painter, r ui.Rect) {
							midX := r.X + r.W/2
							painter.Line(midX, r.Y, midX, r.Y+r.H, 1, p.BorderHairline)
						})
					conflictSummaryColumn(p, readVM, c, false, hoverVerdict)
				})

				if c.TooLarge && !c.Ours.IsBinary && !c.Theirs.IsBinary && act.ForceLoadDiff != nil {
					ui.Row().Style(
						s.Width(s.Fill), s.Padding(12, 16), s.Gap(10), s.Align(s.Center),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline), s.Background(p.BgPane),
					).Children(func() {
						ui.Text("File exceeds automatic 2-Way diff size threshold.").Style(
							s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary), s.Grow(1),
						)
						ActionButton(p, "Load Diff Anyway", BtnSecondary, resolveDisabled(), act.ForceLoadDiff)
					})
				}
			})
		})
	})
}

func conflictSummaryColumn(p theme.Palette, readVM func() ViewModel, c *model.ConflictDiff, ours bool, hoverVerdict *ui.Signal[string]) {
	initVM := readVM()
	_, _, shortSHA, _, _, isDel := conflictSideMeta(initVM, c, ours)
	side := c.Ours
	accent := p.SynType
	verdictKey := "ours"
	if !ours {
		side = c.Theirs
		accent = p.SynFunction
		verdictKey = "theirs"
	}

	sizeStr := FormatBytes(side.ByteSize)
	if side.Absent {
		sizeStr = "Absent (deleted)"
	} else if side.IsBinary {
		sizeStr += " · Binary"
	} else if side.NoTrailingNewline {
		sizeStr += " · No trailing newline"
	}

	revStr := cmp.Or(shortSHA, "—")
	regionStr := conflictHumanLabel(c)
	if len(c.Regions) > 0 {
		regionWord := "regions"
		if len(c.Regions) == 1 {
			regionWord = "region"
		}
		regionStr = fmt.Sprintf("%d conflict %s", len(c.Regions), regionWord)
	}

	markerStr := "Unverified"
	if c.WorkingMarkers == 0 {
		markerStr = "Clean (0 markers)"
	} else if c.WorkingMarkers > 0 {
		markerStr = fmt.Sprintf("%d marker block(s)", c.WorkingMarkers)
	}

	outcomeColor := accent
	if isDel {
		outcomeColor = p.Removed
	}

	rows := []struct {
		key      string
		valFn    func() string
		mono     bool
		valColor s.Color
	}{
		{"Source", func() string { _, l, _, _, _, _ := conflictSideMeta(readVM(), c, ours); return l }, false, p.TextPrimary},
		{"Revision", func() string { return revStr }, true, p.TextPrimary},
		{"Size", func() string { return sizeStr }, true, p.TextPrimary},
		{"Conflicts", func() string { return regionStr }, false, p.TextPrimary},
		{"Working copy", func() string { return markerStr }, false, p.TextSecondary},
		{"Outcome", func() string { _, _, _, _, cons, _ := conflictSideMeta(readVM(), c, ours); return cons }, false, outcomeColor},
	}

	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Padding(16, 18), s.Gap(0), s.Background(p.BgCanvas),
	).Children(func() {
		ui.Box().IgnoreInput(true).Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(2),
			s.Background(func() s.Color {
				if hoverVerdict.Get() == verdictKey {
					return accent
				}
				return s.Transparent
			}),
		)
		for i, r := range rows {
			border := s.Attr{}
			if i > 0 {
				border = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline))
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(9, 0), s.Gap(10), s.Align(s.Start), border).Children(func() {
				ui.Text(r.key).Style(
					s.Width(92), s.NoShrink(true), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
				)
				txt := ui.Text(r.valFn).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(r.valColor),
					s.TextAlign(s.End),
				)
				if r.mono {
					txt.Style(s.Font(theme.FontMono), s.FontFeatures("tnum"))
				}
			})
		}
	})
}
