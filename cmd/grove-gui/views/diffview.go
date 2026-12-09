package views

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const defaultDiffContext = 3

type diffContextState struct {
	lines    int
	fullFile bool
}

func nextContextLines(cur int) int {
	switch {
	case cur < 1:
		return 1
	case cur < 3:
		return 3
	case cur < 6:
		return 6
	case cur < 12:
		return 12
	case cur < 25:
		return 25
	default:
		return cur * 2
	}
}

func prevContextLines(cur int) int {
	switch {
	case cur <= 1:
		return 0
	case cur <= 3:
		return 1
	case cur <= 6:
		return 3
	case cur <= 12:
		return 6
	case cur <= 25:
		return 12
	case cur <= 50:
		return 25
	default:
		return cur / 2
	}
}

const (
	gapEdgeMiddle uint8 = iota
	gapEdgeTop
	gapEdgeBottom
)

type diffRowKind uint8

const (
	diffRowHunk diffRowKind = iota
	diffRowUnified
	diffRowSplit
	diffRowGap
	diffRowContext
)

type diffRow struct {
	kind        diffRowKind
	hunk        int
	left, right int
	gapRemain   int
	gapStart    int
	gapEdge     uint8
	marks       diffMarks
	split       bool
}

type diffRowKey struct {
	kind              diffRowKind
	hunk, left, right int
	split             bool
}

func (r diffRow) key() diffRowKey { return diffRowKey{r.kind, r.hunk, r.left, r.right, r.split} }

type gapExpansion struct{ head, tail int }

type diffMarks uint8

const (
	markAddition diffMarks = 1 << iota
	markDeletion
	markMove
)

// DiffView renders the right-hand hero diff canvas with sticky file header,
// large-file/binary protection, Unified/Side-by-Side modes, and ui.List
// window virtualization so only visible rows are built per frame.
func DiffView(p theme.Palette, vm ViewModel, act Actions) ui.Element {
	return diffView(p, vm, act, nil, ui.NewSignal(""), nil, nil)
}

func diffView(p theme.Palette, vm ViewModel, act Actions, read func() *ViewModel, tableSheet *ui.Signal[string], gaps *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState]) ui.Element {
	return ui.Column().Label("File diff").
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
				diffEmptyState(p, vm)
				return
			}

			diff := vm.CurrentDiff
			switch {
			case diff.Kind == model.DiffKindImage && diff.Image != nil:
				if vm.DiffEnhancing && read != nil {
					enhanced := ui.NewSignal(diff)
					enhancing := ui.NewSignal(true)
					ui.Watch(func() bool {
						next := read()
						return next.DiffRevision == vm.DiffRevision && next.CurrentDiff != nil && !next.DiffEnhancing
					}, func(ready, _ bool) {
						if ready {
							enhanced.Set(read().CurrentDiff)
							enhancing.Set(false)
						}
					})
					imageDiffView(p, vm, diff, act, enhanced.Get, enhancing.Get)
				} else {
					imageDiffView(p, vm, diff, act, nil, nil)
				}
			case diff.Kind == model.DiffKindTable && diff.Table != nil:
				tableDiffView(p, vm, diff, act, tableSheet)
			default:
				if vm.DiffEnhancing && read != nil {
					enhanced := ui.NewSignal(diff)
					ui.Watch(func() bool {
						next := read()
						return next.DiffRevision == vm.DiffRevision && next.CurrentDiff != nil && !next.DiffEnhancing
					}, func(ready, _ bool) {
						if ready {
							enhanced.Set(read().CurrentDiff)
						}
					})
					textDiffView(p, vm, diff, act, read, enhanced.Get, gaps, diffCtx)
				} else {
					textDiffView(p, vm, diff, act, read, nil, gaps, diffCtx)
				}
			}
		})
}

func textDiffView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, read func() *ViewModel, enhanced func() *model.FileDiff, gaps *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState]) {
	textDiffViewWithExtra(p, vm, diff, act, read, enhanced, gaps, diffCtx, nil)
}

func textDiffViewWithExtra(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, read func() *ViewModel, enhanced func() *model.FileDiff, gaps *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState], headerExtra func(theme.Palette)) {
	var adds, dels int
	if vm.MiddleTab != TabHistory && vm.SelectedStash == nil {
		adds, dels = countDiffStats(diff)
	}
	if diff.IsBinary || diff.TooLarge {
		diffFileHeader(p, vm, diff, adds, dels, act, nil, nil, nil, nil, nil, headerExtra)
		diffProtectionCard(p, vm, diff, act)
		return
	}
	current := enhanced
	if current == nil {
		current = func() *model.FileDiff { return diff }
	}
	if gaps == nil {
		gaps = ui.NewSignalFunc(map[int]gapExpansion{}, nil)
	}
	if diffCtx == nil {
		diffCtx = ui.NewSignal(diffContextState{lines: defaultDiffContext})
	}
	filters := func() diffFilters {
		return diffFilters{vm.HideFormatting, vm.IgnoreComments}
	}
	if read != nil {
		filters = ui.NewMemo(func() diffFilters {
			next := read()
			return diffFilters{next.HideFormatting, next.IgnoreComments}
		}).Get
	}
	sideBySide := func() bool {
		if read != nil {
			return read().SideBySide
		}
		return vm.SideBySide
	}
	blocked := func() bool {
		if read != nil {
			return actionsBlocked(read())
		}
		return actionsBlocked(&vm)
	}
	renderRows := func(extra func(theme.Palette)) {
		display := &diffDisplay{current: current, filters: filters, semantic: ui.NewSignal(false), movesOpen: ui.NewSignal(false)}
		nav := &diffHunkNav{active: ui.NewSignal(0), count: ui.NewSignal(len(diff.Hunks)), hasGaps: ui.NewSignal(false)}
		finding, findQuery, findCurrent := ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal(0)
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyF, func() {
			if display.semantic.Peek() {
				display.semantic.Set(false)
			}
			finding.Set(true)
		})
		diffFileHeader(p, vm, diff, adds, dels, act, nav, display, finding, diffCtx, gaps, extra, sideBySide)
		diffStructuralNotes(p, display)
		ui.DynamicOn(display.semantic.Get, func(semantic bool) {
			if semantic {
				semanticDataView(p, current().SemanticData, act)
				return
			}
			diffTextRows(p, vm, act, nav, display, enhanced != nil, gaps, diffCtx, finding, findQuery, findCurrent, sideBySide, blocked)
		})
	}
	if old, next, ok := lfs.ParseDiffPointers(*diff); ok {
		raw := ui.NewSignal(false)
		ui.DynamicOn(raw.Get, func(show bool) {
			if !show {
				diffHeader(p, diff, func() {
					compact := p
					compact.FontCaption = min(p.FontCaption, 11)
					MiniAction(compact, "Show Raw Pointer", "Show Raw Pointer", false, func() { raw.Set(true) }).
						Style(s.Background(p.BgControl))
				}, act)
				lfsPointerCard(p, vm, diff.Path, old, next, act, blocked)
				return
			}
			renderRows(func(compact theme.Palette) {
				if headerExtra != nil {
					headerExtra(compact)
				}
				MiniAction(compact, "Show LFS Pointer Card", "Show LFS Pointer Card", false, func() { raw.Set(false) }).
					Style(s.Background(p.BgControl))
			})
		})
		return
	}
	renderRows(headerExtra)
}

type diffHunkNav struct {
	active   *ui.Signal[int]
	count    *ui.Signal[int]
	hasGaps  *ui.Signal[bool]
	scrollTo func(int)
}

func (n *diffHunkNav) move(delta int) {
	idx := n.active.Peek() + delta
	if idx >= 0 && idx < n.count.Peek() && n.scrollTo != nil {
		n.active.Set(idx)
		n.scrollTo(idx)
	}
}

func diffTextRows(p theme.Palette, vm ViewModel, act Actions, nav *diffHunkNav, display *diffDisplay, enhancing bool, expansions *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState], finding *ui.Signal[bool], findQuery *ui.Signal[string], findCurrent *ui.Signal[int], sideBySide, blocked func() bool) {
	layout := ui.NewMemo(func() *diffRowLayout {
		return flattenDiffRows(display.current(), sideBySide(), display.filters(), diffCtx.Get(), expansions.Get())
	})
	lowerCache := ui.NewMemo(func() *diffLowerCache {
		if !finding.Get() {
			return nil
		}
		return buildDiffLowerCache(display.current())
	})
	type diffFindMatches struct {
		rows []int
		set  map[int]struct{}
	}
	matches := ui.NewMemo(func() *diffFindMatches {
		if !finding.Get() {
			return &diffFindMatches{}
		}
		q := strings.ToLower(findQuery.Get())
		if q == "" {
			return &diffFindMatches{}
		}
		cache := lowerCache.Get()
		rows := layout.Get().rows
		var hits []int
		for i, r := range rows {
			if diffRowMatchesLower(cache, r, q) {
				hits = append(hits, i)
			}
		}
		if len(hits) == 0 {
			return &diffFindMatches{}
		}
		set := make(map[int]struct{}, len(hits))
		for _, idx := range hits {
			set[idx] = struct{}{}
		}
		return &diffFindMatches{rows: hits, set: set}
	})
	activeMatchRow := ui.NewMemo(func() int {
		hits := matches.Get().rows
		if len(hits) == 0 {
			return -1
		}
		idx := max(0, min(findCurrent.Get(), len(hits)-1))
		return hits[idx]
	})
	activeMatchSel := ui.NewSelector(activeMatchRow)
	ui.Watch(findQuery.Get, func(_, _ string) { findCurrent.Set(0) })
	ui.FindBar(finding, findQuery, func() int { return len(matches.Get().rows) }, findCurrent)

	discardOpen := ui.NewSignal(false)
	var discardTarget model.DiffHunk
	onDiscard := func(h model.DiffHunk) {
		discardTarget = h
		discardOpen.Set(true)
	}
	diffDiscardHunkDialog(p, vm, display.current, discardOpen, &discardTarget, act, blocked)

	type layoutMeta struct {
		hunks   int
		hasGaps bool
	}
	ui.Watch(func() layoutMeta {
		l := layout.Get()
		return layoutMeta{hunks: len(l.hunks), hasGaps: l.gapCount > 0}
	}, func(m, _ layoutMeta) {
		nav.count.Set(m.hunks)
		nav.active.Set(min(nav.active.Peek(), max(0, m.hunks-1)))
		nav.hasGaps.Set(m.hasGaps)
	})
	ui.DynamicOn(func() bool { return len(layout.Get().rows) == 0 }, func(empty bool) {
		if empty {
			title, detail := "No textual diff", "File has no line changes to display."
			if len(ui.Untrack(display.current).Hunks) > 0 {
				title, detail = "All changes hidden", "Use Fmt or Cmt to show filtered changes."
			}
			EmptyState(p, title, detail)
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Align(s.Stretch), s.Overflow(s.Clip)).Children(func() {
			scroll := ui.NewScrollState()
			var list *ui.ListElement[diffRow, diffRowKey]
			lineOpts := diffLineOpts{wordWrap: vm.WordWrap, showInvisibles: vm.ShowInvisibles}
			var rawLines map[ui.Element]invisibleLine
			box := ui.Box().Selectable().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
			if vm.ShowInvisibles {
				rawLines = make(map[ui.Element]invisibleLine)
				lineOpts.onInvisible = func(el ui.Element, inv invisibleLine) {
					rawLines[el] = inv
					ui.OnCleanup(func() { delete(rawLines, el) })
				}
				box.CopyData(func(parts []ui.SelectedText) transfer.Data {
					return transfer.TextData(copyInvisibleSelection(parts, rawLines))
				})
			}
			box.Children(func() {
				list = ui.List(func() []diffRow { return layout.Get().rows }, diffRow.key, func(r diffRow, lr ui.ListRow) {
					if r.kind == diffRowGap {
						diffGapRow(p, r, expansions, func(line int) {
							for i, row := range layout.Get().rows {
								if row.hunk != r.hunk {
									continue
								}
								if row.kind == diffRowGap || row.kind == diffRowContext && row.right == line {
									list.ScrollTo(i, s.Center)
									return
								}
							}
						})
						return
					}
					renderRow := func(current *model.FileDiff) {
						switch r.kind {
						case diffRowHunk:
							diffHunkHeaderRowWithDiscard(p, vm, current.Status, current.Hunks[r.hunk], act, onDiscard, blocked)
						case diffRowContext:
							diffContextLine(p, r.split, current, r.left, r.right, lineOpts)
						case diffRowUnified:
							diffLineView(p, current.Hunks[r.hunk].Lines[r.left], true, lineOpts)
						case diffRowSplit:
							lines := current.Hunks[r.hunk].Lines
							var left, right *model.DiffLine
							if r.left >= 0 {
								left = &lines[r.left]
							}
							if r.right >= 0 {
								right = &lines[r.right]
							}
							diffSplitLineRow(p, left, right, lineOpts)
						}
					}
					if enhancing {
						// The keyed list keeps its anchor when Phase 2 inserts gap rows.
						ui.DynamicOn(display.current, renderRow)
					} else {
						renderRow(ui.Untrack(display.current))
					}
					if r.kind != diffRowHunk {
						ui.Box().IgnoreInput(true).Style(
							s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill),
							s.Background(func() s.Color {
								if !finding.Get() {
									return s.Transparent
								}
								idx := lr.Index()
								if activeMatchSel.Is(idx) {
									return p.Accent.Alpha(0.14)
								}
								if _, ok := matches.Get().set[idx]; ok {
									return p.Accent.Alpha(0.06)
								}
								return s.Transparent
							}),
						)
					}
				}).EstimatedRowHeight(p.DiffLineHeight).Overscan(8)
				list.RowWidth(func() float64 {
					if sideBySide() || vm.WordWrap {
						return 0
					}
					extra := 0
					if vm.ShowInvisibles {
						extra = 4
					}
					width := 2*p.GutterColWidth + 40 + float32(layout.Get().maxChars+extra)*p.DiffCharWidth
					if width > 480 {
						return float64(width)
					}
					return 0
				})
				list.TrackScroll(scroll)
				list.Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
			})
			ui.Watch(func() int {
				if !finding.Get() {
					return -1
				}
				return activeMatchRow.Get()
			}, func(rowIdx, _ int) {
				if rowIdx >= 0 {
					list.ScrollTo(rowIdx, s.Center)
				}
			})
			nav.scrollTo = func(i int) {
				if hunks := layout.Get().hunks; i < len(hunks) {
					list.ScrollTo(hunks[i], s.Start)
				}
			}
			diffOverview(p, layout.Get, scroll, list.Visible, func(i int) {
				data := layout.Get()
				list.ScrollTo(i, s.Start)
				h := 0
				for j, row := range data.hunks {
					if row > i {
						break
					}
					h = j
				}
				nav.active.Set(h)
			})
		})
	})
}

type diffLowerCache struct {
	hunks    [][]string
	newLines []string
	newCtx   map[int]string
}

func buildDiffLowerCache(diff *model.FileDiff) *diffLowerCache {
	if diff == nil {
		return nil
	}
	hunks := make([][]string, len(diff.Hunks))
	for i, h := range diff.Hunks {
		lines := make([]string, len(h.Lines))
		for j, l := range h.Lines {
			lines[j] = strings.ToLower(l.Text)
		}
		hunks[i] = lines
	}
	return &diffLowerCache{hunks: hunks, newLines: diff.NewLines}
}

func (c *diffLowerCache) lowerForLine(idx int) string {
	if c == nil || idx < 0 || idx >= len(c.newLines) {
		return ""
	}
	if v, ok := c.newCtx[idx]; ok {
		return v
	}
	v := strings.ToLower(c.newLines[idx])
	if c.newCtx == nil {
		c.newCtx = make(map[int]string)
	}
	c.newCtx[idx] = v
	return v
}

func diffRowMatchesLower(cache *diffLowerCache, r diffRow, lowerQuery string) bool {
	if cache == nil {
		return false
	}
	switch r.kind {
	case diffRowUnified:
		if r.hunk >= 0 && r.hunk < len(cache.hunks) && r.left >= 0 && r.left < len(cache.hunks[r.hunk]) {
			return strings.Contains(cache.hunks[r.hunk][r.left], lowerQuery)
		}
	case diffRowSplit:
		if r.hunk >= 0 && r.hunk < len(cache.hunks) {
			lines := cache.hunks[r.hunk]
			if r.left >= 0 && r.left < len(lines) && strings.Contains(lines[r.left], lowerQuery) {
				return true
			}
			if r.right >= 0 && r.right < len(lines) && strings.Contains(lines[r.right], lowerQuery) {
				return true
			}
		}
	case diffRowContext:
		if r.right > 0 && r.right <= len(cache.newLines) {
			return strings.Contains(cache.lowerForLine(r.right-1), lowerQuery)
		}
	}
	return false
}

func diffDiscardHunkDialog(p theme.Palette, vm ViewModel, current func() *model.FileDiff, open *ui.Signal[bool], target *model.DiffHunk, act Actions, blocked func() bool) {
	cancel := func() { open.Set(false) }
	confirm := func() {
		if blocked() {
			return
		}
		h := *target
		open.Set(false)
		if act.DiscardHunk != nil {
			act.DiscardHunk(h)
		}
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		ui.Shortcut(0, ui.KeyEnter, confirm)
		backdrop.Style(s.Background(p.Backdrop), s.Padding(24))
		panel.Label("Discard Hunk?").Style(
			s.Width(420),
			s.MaxWidth(s.Fill),
			s.Background(p.BgElevated),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Shadow(modalShadowFor(p)),
			s.Overflow(s.Clip),
			modalPanelTransition(),
		)
		h := *target
		header := strings.TrimSpace(h.Header)
		if header == "" {
			header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
		}
		path := vm.SelectedFilePath
		if cur := ui.Untrack(current); cur != nil && cur.Path != "" {
			path = cur.Path
		}
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			modalHeader(p, "Discard Hunk?", cancel)
			HairlineH(p)
			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
				ui.Text("Discard this unstaged hunk from your working tree?").Style(
					s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary),
				)
				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(3), s.Radius(theme.RadiusMd),
					s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
					if path != "" {
						ui.Text(path).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					}
					ui.Text(header).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
				ui.Text("This hunk will be reverted to the index and cannot be undone.").Style(
					s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary),
				)
			})
			HairlineH(p)
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8), s.Justify(s.End), s.Align(s.Center), s.Background(p.BgPane)).Children(func() {
				ActionButton(p, "Cancel", BtnSecondary, false, cancel)
				actionButton(func() theme.Palette { return p }, "Discard Hunk", func() ButtonVariant { return BtnDanger }, blocked, confirm).AutoFocus()
			})
		})
	})
}

func lfsPointerCard(p theme.Palette, vm ViewModel, path string, old, next *model.LFSPointer, act Actions, blocked func() bool) {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(24)).Children(func() {
			ui.Column().Style(s.Width(440), s.MaxWidth(s.Fill), s.Padding(20), s.Gap(10), s.Radius(theme.RadiusLg),
				s.Background(p.BgElevated), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(cardShadow)).
				Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text("Git LFS Pointer").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontModalTitle),
							s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
						Badge(p, "LFS", p.Accent, p.AccentSubtle)
					})
					lfsPointerSizes(p, old, next)
					lfsPointerOID(p, old, next, act)
					status, fg := "Local download status is unavailable.", p.TextMuted
					switch vm.LFSDiffLocalPresence {
					case LFSLocalPointer:
						status, fg = "Local file is still an LFS pointer — pull to download binary content.", p.HealthWarn
					case LFSLocalDownloaded:
						status = "Binary content is downloaded locally."
					}
					ui.Text(status).Style(s.FontSize(p.FontCaption), s.TextColor(fg))
					ui.Row().Style(s.Gap(8), s.MarginTop(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
						actionButton(func() theme.Palette { return p }, "Pull LFS File", func() ButtonVariant { return BtnPrimary },
							func() bool { return blocked() || vm.LFSDiffLocalPresence == LFSLocalDownloaded || act.LFSPullFile == nil },
							func() { act.LFSPullFile(path) })
						ActionButton(p, "Manage LFS…", BtnSecondary, act.OpenLFSModal == nil, act.OpenLFSModal)
					})
				})
		})
	})
}

func lfsPointerSizes(p theme.Palette, old, next *model.LFSPointer) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.Font(theme.FontMono), s.FontFeatures("tnum")).Children(func() {
		if old != nil {
			ui.Text(FormatBytes(old.SizeBytes)).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
		}
		if old != nil && next != nil {
			ui.Text("→").Style(s.TextColor(p.TextMuted))
		}
		if next != nil {
			ui.Text(FormatBytes(next.SizeBytes)).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
		}
		switch {
		case old == nil:
			Badge(p, "New LFS object", p.Added, p.AddedBg)
		case next == nil:
			Badge(p, "Removed LFS object", p.Removed, p.RemovedBg)
		case next.SizeBytes > old.SizeBytes:
			Badge(p, "+"+FormatBytes(next.SizeBytes-old.SizeBytes), p.Added, p.AddedBg)
		case next.SizeBytes < old.SizeBytes:
			Badge(p, "−"+FormatBytes(old.SizeBytes-next.SizeBytes), p.Removed, p.RemovedBg)
		}
	})
}

func lfsPointerOID(p theme.Palette, old, next *model.LFSPointer, act Actions) {
	var full, short []string
	for _, ptr := range []*model.LFSPointer{old, next} {
		if ptr == nil || (len(full) > 0 && full[0] == "sha256:"+ptr.OID) {
			continue
		}
		full = append(full, "sha256:"+ptr.OID)
		short = append(short, "sha256:"+shortHash(ptr.OID, 12)+"…")
	}
	copyOID := full[len(full)-1]
	ui.ButtonBase().Label("Copy LFS OID").OnClick(copyValue(copyOID, "LFS OID", act)).Tooltip(strings.Join(full, " → ")).
		Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Padding(6, 10), s.Background(p.BgPane),
			s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Radius(6), s.Cursor(s.CursorPointer)).
		Children(func() {
			ui.Text("OID").Style(s.NoShrink(true), s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextMuted))
			ui.Text(strings.Join(short, " → ")).Style(s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
				s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
		})
}

func diffEmptyState(p theme.Palette, vm ViewModel) {
	title, subtitle := "No file selected", "Choose a file from the list to inspect its diff."
	if vm.MiddleTab == TabChanges && vm.SelectedStash == nil && len(vm.Changes) == 0 {
		title, subtitle = "Working tree clean", "No uncommitted changes."
		branch := vm.SelectedRepo.Branch
		if vm.SelectedWorktree != nil && vm.SelectedWorktree.Branch != "" {
			branch = vm.SelectedWorktree.Branch
		}
		if branch != "" {
			subtitle = fmt.Sprintf("Working tree is clean on %s.", branch)
		}
	}
	EmptyState(p, title, subtitle, func() { groveWatermark(p) })
}

func diffFileHeader(p theme.Palette, vm ViewModel, diff *model.FileDiff, adds, dels int, act Actions, nav *diffHunkNav, display *diffDisplay, finding *ui.Signal[bool], diffCtx *ui.Signal[diffContextState], gaps *ui.Signal[map[int]gapExpansion], headerExtra func(theme.Palette), sideBySide ...func() bool) {
	isSideBySide := func() bool {
		if len(sideBySide) > 0 && sideBySide[0] != nil {
			return sideBySide[0]()
		}
		return vm.SideBySide
	}
	semanticMode := func() bool { return display != nil && display.semantic.Get() }
	hasSemantic := func() bool {
		if display == nil {
			return false
		}
		data := display.current().SemanticData
		return data != nil && data.Error == ""
	}
	primary := p
	primary.FontCaption = min(p.FontCaption, 11)
	diffHeader(p, diff, func() {
		if vm.MiddleTab != TabHistory && vm.SelectedStash == nil {
			fileStats(primary, adds, dels, p.Added, p.Removed)
		}
		if nav != nil {
			ui.Show(func() bool { return !semanticMode() }, func() {
				diffHeaderToolbar(primary, vm, act, nav, display, diffCtx, gaps, isSideBySide)
			})
		}
	}, act)

	if nav == nil && !diff.Truncated && headerExtra == nil {
		return
	}
	compact := p
	compact.FontCaption = min(p.FontCaption, 12)
	ui.Show(func() bool {
		return !semanticMode() || diff.Truncated || headerExtra != nil || hasSemantic()
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Padding(3, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
			s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
			if diff.Truncated {
				Badge(compact, "truncated", p.HealthWarn, p.HealthWarn.Alpha(.14))
			}
			if headerExtra != nil {
				headerExtra(compact)
			}
			if display != nil {
				ui.DynamicOn(display.current, func(diff *model.FileDiff) { diffSemanticControls(compact, diff, display, act) })
			}
			if nav != nil {
				ui.Show(func() bool { return !semanticMode() }, func() {
					ui.Show(func() bool { return nav.count.Get() > 0 }, func() {
						ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Children(func() {
							MiniAction(compact, "↑", "Prev Change", false, func() { nav.move(-1) }).Disabled(func() bool { return nav.active.Get() == 0 })
							ui.Text(func() string { return fmt.Sprintf("%d/%d", nav.active.Get()+1, nav.count.Get()) }).Style(
								s.Font(theme.FontMono), s.NoShrink(true), s.FontSize(compact.FontCaption), s.TextColor(p.TextMuted))
							MiniAction(compact, "↓", "Next Change", false, func() { nav.move(1) }).Disabled(func() bool { return nav.active.Get()+1 == nav.count.Get() })
						})
					})
					if finding != nil {
						MiniAction(compact, "", "Find in diff (⌥⌘F)", false, func() { finding.Set(!finding.Peek()) }, vecSearch).
							Label("Find in diff").AccessSelected(finding.Get).
							Style(s.Background(func() s.Color {
								if finding.Get() {
									return p.AccentSubtle
								}
								return s.Transparent
							}))
					}
				})
			}
		})
	})
}

func diffHeaderToolbar(p theme.Palette, vm ViewModel, act Actions, nav *diffHunkNav, display *diffDisplay, diffCtx *ui.Signal[diffContextState], gaps *ui.Signal[map[int]gapExpansion], isSideBySide func() bool) {
	hasSources := func() bool {
		if display == nil {
			return false
		}
		cur := display.current()
		return len(cur.OldLines) > 0 && len(cur.NewLines) > 0
	}
	clearGaps := func() {
		if gaps != nil && len(gaps.Peek()) > 0 {
			gaps.Set(map[int]gapExpansion{})
		}
	}
	lessDisabled := func() bool {
		if diffCtx == nil || nav.count.Get() == 0 {
			return true
		}
		st := diffCtx.Get()
		return !st.fullFile && st.lines <= 0
	}
	moreDisabled := func() bool {
		if diffCtx == nil || nav.count.Get() == 0 {
			return true
		}
		st := diffCtx.Get()
		if st.fullFile {
			return true
		}
		return st.lines >= defaultDiffContext && !nav.hasGaps.Get()
	}
	fullDisabled := func() bool {
		if diffCtx == nil {
			return true
		}
		st := diffCtx.Get()
		if st.fullFile {
			return false
		}
		if nav.count.Get() == 0 {
			return true
		}
		return !nav.hasGaps.Get() && !(hasSources() && st.lines < defaultDiffContext)
	}
	fullActive := func() bool { return diffCtx != nil && diffCtx.Get().fullFile }

	ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(1)).Children(func() {
		diffIconToggle(p, "Ignore whitespace changes", "Ignore whitespace changes",
			func() bool { return vm.IgnoreWhitespace }, func() bool { return act.ToggleIgnoreWhitespace == nil },
			act.ToggleIgnoreWhitespace, vecIgnoreWhitespace)
		diffIconToggle(p, "Show invisible characters", "Show invisible characters",
			func() bool { return vm.ShowInvisibles }, func() bool { return act.ToggleShowInvisibles == nil },
			act.ToggleShowInvisibles, vecInvisibles)
		diffIconToggle(p, "Wrap lines", "Wrap lines",
			func() bool { return vm.WordWrap }, func() bool { return act.ToggleWordWrap == nil },
			act.ToggleWordWrap, vecWordWrap)
		diffIconToggle(p, "Show fewer context lines", "Show fewer context lines",
			func() bool { return false }, lessDisabled, func() {
				st := diffCtx.Peek()
				clearGaps()
				if st.fullFile {
					st.fullFile = false
				} else {
					st.lines = prevContextLines(st.lines)
				}
				diffCtx.Set(st)
			}, vecContextLess)
		diffIconToggle(p, "Show more context lines", "Show more context lines",
			func() bool { return false }, moreDisabled, func() {
				st := diffCtx.Peek()
				if !st.fullFile {
					st.lines = nextContextLines(st.lines)
					diffCtx.Set(st)
				}
			}, vecContextMore)
		diffIconToggle(p, "Show entire file", "Show entire file",
			fullActive, fullDisabled, func() {
				st := diffCtx.Peek()
				st.fullFile = !st.fullFile
				if !st.fullFile {
					clearGaps()
				}
				diffCtx.Set(st)
			}, vecContextFull)
		diffIconToggle(p, "Side-by-Side", "Side-by-Side diff",
			isSideBySide, func() bool { return act.ToggleSideBySide == nil },
			act.ToggleSideBySide, vecSideBySide)
	})
}

func diffIconToggle(p theme.Palette, label, tooltip string, active, disabled func() bool, onClick func(), icon vectorIcon) ui.Element {
	btn := ui.ButtonBase().Label(label).Tooltip(tooltip).AccessSelected(active).Disabled(disabled).
		Style(
			s.Width(20),
			s.Height(max(18, min(22, p.SearchHeight-6))),
			s.Padding(0),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.NoShrink(true),
			miniActionTransition(),
			s.Dynamic(func() s.Attr {
				if disabled() {
					return s.Of(s.Background(s.Transparent), s.Cursor(s.CursorDefault))
				}
				bg := s.Transparent
				hoverBg := p.BgHover
				if active() {
					bg = p.AccentSubtle
					hoverBg = p.AccentSubtle
				}
				return s.Of(s.Background(bg), s.Cursor(s.CursorPointer), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(p.BgPressed)))
			}),
		)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.DynamicOn(func() s.Color {
			if disabled() {
				return p.TextMuted.Alpha(0.5)
			}
			if active() {
				return p.Accent
			}
			return p.TextSecondary
		}, func(col s.Color) { icon(col) })
	})
}

func diffHeader(p theme.Palette, diff *model.FileDiff, controls func(), act ...Actions) {
	header := ui.Row().Style(s.Width(s.Fill), s.Height(p.SearchHeight+4), s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
		s.Background(p.BgPane), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline))
	if controls != nil {
		header.Style(s.Height(p.SearchHeight+2), s.Padding(0, 6), s.Gap(3))
	}
	var actions Actions
	if len(act) > 0 {
		actions = act[0]
	}
	header.Children(func() {
		GitStatusBadge(p, diff.Status)
		diffBreadcrumb(p, diff.OldPath, diff.Path, actions)
		if controls != nil {
			controls()
		}
	})
}

func diffBreadcrumb(p theme.Palette, oldPath, path string, act Actions) {
	tip := filePathLabel(oldPath, path)
	copyPath := path
	if copyPath == "" {
		copyPath = tip
	}
	context := ui.Current()
	button := ui.ButtonBase().Label(tip).Tooltip(tip + " — click to copy path").OnClick(func() {
		context.WriteClipboard(copyPath)
		if act.ShowCopied != nil {
			act.ShowCopied("relative path")
		}
	}).Style(
		s.Grow(1), s.MinWidth(64), s.Height(s.Fill), s.Padding(0, 5), s.Radius(theme.RadiusSm),
		s.Align(s.Center), s.Overflow(s.Clip), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
	)
	button.Children(func() {
		part := func(text string, color s.Color, shrink float32) {
			ui.Text(text).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
				s.TextColor(color), s.MinWidth(0), s.Shrink(shrink), s.SingleLine(true), s.Ellipsis("…"))
		}
		if oldPath != "" && oldPath != path {
			part(oldPath+" → ", p.TextMuted, 100)
		}
		dir, base := splitDirBase(path)
		if dir != "" {
			part(dir, p.TextMuted, 100)
		}
		part(base, p.TextPrimary, 1)
	})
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
				openDiffInEditor(p, vm, diff.Path, act)
			})
		})
	})
}

func openDiffInEditor(p theme.Palette, vm ViewModel, path string, act Actions) {
	ActionButton(p, "Open in "+vm.editorLabel(), BtnSecondary,
		vm.SelectedWorktreePath == "" || vm.externalApps().Editor == "" || (act.OpenFileExternal == nil && act.OpenExternal == nil), func() {
			if act.OpenFileExternal != nil {
				act.OpenFileExternal(path)
			} else if act.OpenExternal != nil {
				act.OpenExternal(workspace.ToolEditor)
			}
		})
}

func diffHunkHeaderRow(p theme.Palette, vm ViewModel, hunk model.DiffHunk, act Actions) {
	status := ""
	if vm.CurrentDiff != nil {
		status = vm.CurrentDiff.Status
	}
	diffHunkHeaderRowWithDiscard(p, vm, status, hunk, act, nil)
}

func diffHunkHeaderRowWithDiscard(p theme.Palette, vm ViewModel, status string, hunk model.DiffHunk, act Actions, onDiscard func(model.DiffHunk), blocked ...func() bool) {
	isBlocked := func() bool {
		if len(blocked) > 0 && blocked[0] != nil {
			return blocked[0]()
		}
		return actionsBlocked(&vm)
	}
	header := strings.TrimSpace(hunk.Header)
	if header == "" {
		header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldCount, hunk.NewStart, hunk.NewCount)
	}
	spans := []ui.Span{{Text: header}}
	if rest, ok := strings.CutPrefix(header, "@@"); ok {
		if ranges, suffix, found := strings.Cut(rest, "@@"); found {
			if hunk.Scope != "" {
				suffix = " " + hunk.Scope
			}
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
		if vm.MiddleTab == TabChanges && vm.SelectedStash == nil {
			h := hunk
			if act.StageHunk != nil {
				if vm.SelectedFileStaged {
					HunkActionPill(p, "Unstage Hunk", false, func() { act.StageHunk(h, true) }).Disabled(isBlocked)
				} else {
					HunkActionPill(p, "Stage Hunk", false, func() { act.StageHunk(h, false) }).Disabled(isBlocked)
				}
			}
			if !vm.SelectedFileStaged && act.DiscardHunk != nil && onDiscard != nil && status != "?" {
				HunkActionPill(p, "Discard Hunk", true, func() { onDiscard(h) }).Disabled(isBlocked)
			}
		}
		ui.Spans(spans).Unselectable().Style(
			s.MinWidth(0),
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.TextColor(p.HunkHeaderText),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
	})
}

func diffSplitLineRow(p theme.Palette, left, right *model.DiffLine, opts ...diffLineOpts) {
	var o diffLineOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	rowHeight, rowAlign := s.Height(p.DiffLineHeight), s.Align(s.Center)
	if o.wordWrap {
		rowHeight, rowAlign = s.MinHeight(p.DiffLineHeight), s.Align(s.Stretch)
	}
	ui.Row().Style(
		s.Width(s.Fill),
		rowHeight,
		rowAlign,
	).Children(func() {
		diffSplitCell(p, left, true, o)
		HairlineV(p)
		diffSplitCell(p, right, false, o)
	})
}

func diffSplitCell(p theme.Palette, line *model.DiffLine, isLeft bool, opts diffLineOpts) {
	cellHeight, cellAlign := s.Height(p.DiffLineHeight), s.Align(s.Center)
	if opts.wordWrap {
		cellHeight, cellAlign = s.MinHeight(p.DiffLineHeight), s.Align(s.Stretch)
	}
	if line == nil {
		ui.Box().Style(
			s.Grow(1),
			s.Basis(0),
			s.MinWidth(0),
			cellHeight,
			s.Direction(s.Horizontal),
			cellAlign,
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
		cellHeight,
		cellAlign,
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
		ui.Text(sign).Unselectable().Style(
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
			s.TabSize(4),
			s.Grow(1),
			s.MinWidth(0),
		)
		if !opts.wordWrap {
			codeStyle = s.Of(codeStyle, s.NoWrap(true))
		}
		renderDiffCode(p, *line, codeStyle, opts)
	})
}

type invisibleLine struct {
	raw     []rune
	runeMap []int
}

func (l invisibleLine) slice(start, end int) string {
	start = max(0, min(start, len(l.runeMap)))
	end = max(start, min(end, len(l.runeMap)))
	var out strings.Builder
	for i := start; i < end; i++ {
		if idx := l.runeMap[i]; idx >= 0 && idx < len(l.raw) {
			out.WriteRune(l.raw[idx])
		}
	}
	return out.String()
}

func copyInvisibleSelection(parts []ui.SelectedText, rawLines map[ui.Element]invisibleLine) string {
	var out strings.Builder
	for i, part := range parts {
		if i > 0 {
			out.WriteByte('\n')
		}
		if inv, ok := rawLines[part.Element]; ok {
			out.WriteString(inv.slice(part.Start, part.End))
			continue
		}
		runes := []rune(part.Text)
		s0 := max(0, min(part.Start, len(runes)))
		s1 := max(s0, min(part.End, len(runes)))
		out.WriteString(string(runes[s0:s1]))
	}
	return out.String()
}

func buildInvisibleSpans(p theme.Palette, line model.DiffLine) ([]ui.Span, invisibleLine) {
	tokens := line.Tokens
	if len(tokens) == 0 {
		tokens = []model.HighlightToken{{Text: line.Text}}
	}
	muted := p.TextMuted.Alpha(0.55)
	var spans []ui.Span
	var raw []rune
	var runeMap []int
	col := 0

	for _, tok := range tokens {
		colFg := p.SyntaxColor(tok.Type)
		if tok.Type == "" {
			if tok.ColorHex != "" {
				if parsed, err := s.ParseHex(tok.ColorHex); err == nil {
					colFg = parsed
				}
			} else {
				colFg = p.SynPlain
			}
		}
		codeAttr := s.TextColor(colFg)
		if p.SyntaxItalic(tok.Type) {
			codeAttr = s.Of(codeAttr, s.Italic(true))
		}
		invAttr := s.TextColor(muted)
		if tok.Changed {
			var bg s.Color
			switch line.Kind {
			case model.DiffAddition:
				bg = p.AddedWordBg
			case model.DiffDeletion:
				bg = p.RemovedWordBg
			}
			if bg != (s.Color{}) {
				wordAttr := s.Of(s.Background(bg), s.Radius(2))
				codeAttr = s.Of(codeAttr, wordAttr)
				invAttr = s.Of(invAttr, wordAttr)
			}
		}

		var buf strings.Builder
		bufInv := false
		flush := func() {
			if buf.Len() == 0 {
				return
			}
			attr := codeAttr
			if bufInv {
				attr = invAttr
			}
			spans = append(spans, ui.Span{Text: buf.String(), Style: attr})
			buf.Reset()
		}
		for _, r := range tok.Text {
			rawIdx := len(raw)
			raw = append(raw, r)
			switch r {
			case ' ':
				if !bufInv {
					flush()
					bufInv = true
				}
				buf.WriteRune('·')
				runeMap = append(runeMap, rawIdx)
				col++
			case '\t':
				if !bufInv {
					flush()
					bufInv = true
				}
				width := 4 - col%4
				buf.WriteRune('→')
				runeMap = append(runeMap, rawIdx)
				for range width - 1 {
					buf.WriteByte(' ')
					runeMap = append(runeMap, -1)
				}
				col += width
			case '\r':
				if !bufInv {
					flush()
					bufInv = true
				}
				buf.WriteRune('␍')
				runeMap = append(runeMap, rawIdx)
				col++
			default:
				if bufInv {
					flush()
					bufInv = false
				}
				buf.WriteRune(r)
				runeMap = append(runeMap, rawIdx)
				col++
			}
		}
		flush()
	}
	spans = append(spans, ui.Span{Text: "¶", Style: s.TextColor(muted)})
	runeMap = append(runeMap, -1)
	return spans, invisibleLine{raw: raw, runeMap: runeMap}
}

type diffRowLayout struct {
	rows     []diffRow
	hunks    []int
	maxChars int
	gapCount int
	overview []diffMarks
}

func hunkVisibleLines(lines []model.DiffLine, contextLines int) (keep []bool, leadTrim, trailTrim int) {
	if contextLines >= defaultDiffContext || len(lines) == 0 {
		return nil, 0, 0
	}
	hasChange := false
	for _, l := range lines {
		if l.Kind != model.DiffContext {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return nil, 0, 0
	}
	keep = make([]bool, len(lines))
	dist := contextLines + 1
	for i, l := range lines {
		if l.Kind != model.DiffContext {
			dist = 0
		} else if dist <= contextLines {
			dist++
		}
		if dist <= contextLines {
			keep[i] = true
		}
	}
	dist = contextLines + 1
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Kind != model.DiffContext {
			dist = 0
		} else if dist <= contextLines {
			dist++
		}
		if dist <= contextLines {
			keep[i] = true
		}
	}
	for leadTrim < len(keep) && !keep[leadTrim] {
		leadTrim++
	}
	for trailTrim < len(keep)-leadTrim && !keep[len(keep)-1-trailTrim] {
		trailTrim++
	}
	return keep, leadTrim, trailTrim
}

func flattenDiffRows(diff *model.FileDiff, sideBySide bool, filters diffFilters, diffCtx diffContextState, expansions map[int]gapExpansion) *diffRowLayout {
	data := &diffRowLayout{}
	hidden := make(map[int]bool)
	var movedOld, movedNew []int
	if diff.Structure != nil {
		if filters.formatting {
			for _, h := range diff.Structure.FormattingHunks {
				hidden[h] = true
			}
		}
		if filters.comments {
			for _, h := range diff.Structure.CommentHunks {
				hidden[h] = true
			}
		}
		if len(diff.Structure.Moves) > 0 {
			movedOld, movedNew = make([]int, len(diff.OldLines)+2), make([]int, len(diff.NewLines)+2)
			for _, move := range diff.Structure.Moves {
				if move.OldStart > 0 && move.OldEnd+1 < len(movedOld) {
					movedOld[move.OldStart]++
					movedOld[move.OldEnd+1]--
				}
				if move.NewStart > 0 && move.NewEnd+1 < len(movedNew) {
					movedNew[move.NewStart]++
					movedNew[move.NewEnd+1]--
				}
			}
			for i := 1; i < len(movedOld); i++ {
				movedOld[i] += movedOld[i-1]
			}
			for i := 1; i < len(movedNew); i++ {
				movedNew[i] += movedNew[i-1]
			}
		}
	}
	if len(hidden) == len(diff.Hunks) {
		return data
	}
	lineMarks := func(line model.DiffLine) diffMarks {
		var marks diffMarks
		switch line.Kind {
		case model.DiffAddition:
			marks |= markAddition
		case model.DiffDeletion:
			marks |= markDeletion
		}
		if line.OldLine > 0 && line.OldLine < len(movedOld) && movedOld[line.OldLine] > 0 ||
			line.NewLine > 0 && line.NewLine < len(movedNew) && movedNew[line.NewLine] > 0 {
			marks |= markMove
		}
		return marks
	}
	needFullEq := diff.Truncated || (len(diff.Hunks) > 0 && diff.Hunks[0].IgnoreWhitespace)
	extraCtx := 0
	if !diffCtx.fullFile && diffCtx.lines > defaultDiffContext {
		extraCtx = diffCtx.lines - defaultDiffContext
	}
	oldAt, newAt := 1, 1
	appendGap := func(i, oldEnd, newEnd int, hasPrev, hasNext bool) {
		size := newEnd - newAt
		if oldAt < 1 || newAt < 1 || size <= 0 || size != oldEnd-oldAt || newEnd > len(diff.NewLines)+1 || oldEnd > len(diff.OldLines)+1 {
			return
		}
		if diff.OldLines[oldAt-1] != diff.NewLines[newAt-1] || diff.OldLines[oldEnd-2] != diff.NewLines[newEnd-2] {
			return
		}
		if needFullEq && !slices.Equal(diff.OldLines[oldAt-1:oldEnd-1], diff.NewLines[newAt-1:newEnd-1]) {
			return
		}
		appendContext := func(offset int) {
			oldLine, newLine := oldAt+offset, newAt+offset
			data.rows = append(data.rows, diffRow{kind: diffRowContext, hunk: i, left: oldLine, right: newLine,
				marks: lineMarks(model.DiffLine{OldLine: oldLine, NewLine: newLine}), split: sideBySide})
			if !sideBySide {
				data.maxChars = max(data.maxChars, utf8.RuneCountInString(diff.NewLines[newLine-1]))
			}
		}
		if diffCtx.fullFile {
			for j := range size {
				appendContext(j)
			}
			return
		}
		expansion := expansions[i]
		extraHead, extraTail := 0, 0
		if hasPrev {
			extraHead = extraCtx
		}
		if hasNext {
			extraTail = extraCtx
		}
		head := min(extraHead+expansion.head, size)
		tail := min(extraTail+expansion.tail, size-head)
		for j := range head {
			appendContext(j)
		}
		if remain := size - head - tail; remain > 0 {
			edge := gapEdgeMiddle
			if !hasPrev {
				edge = gapEdgeTop
			} else if !hasNext {
				edge = gapEdgeBottom
			}
			data.rows = append(data.rows, diffRow{kind: diffRowGap, hunk: i, gapRemain: remain, gapStart: newAt + head, gapEdge: edge})
			data.gapCount++
		}
		for j := size - tail; j < size; j++ {
			appendContext(j)
		}
	}
	prevVisible := false
	for h, hunk := range diff.Hunks {
		nextOld := max(1, hunk.OldStart)
		nextNew := max(1, hunk.NewStart)
		if hunk.OldCount == 0 && hunk.OldStart > 0 {
			nextOld++
		}
		if hunk.NewCount == 0 && hunk.NewStart > 0 {
			nextNew++
		}
		var keep []bool
		var leadTrim, trailTrim int
		if !hidden[h] && !diffCtx.fullFile {
			keep, leadTrim, trailTrim = hunkVisibleLines(hunk.Lines, diffCtx.lines)
		}
		if !hidden[h] {
			appendGap(h, nextOld+leadTrim, nextNew+leadTrim, prevVisible, true)
		}
		oldAt, newAt = nextOld+hunk.OldCount-trailTrim, nextNew+hunk.NewCount-trailTrim
		if hidden[h] {
			continue
		}
		prevVisible = true
		appendRow := func(kind diffRowKind, left, right int) {
			var marks diffMarks
			if left >= 0 {
				marks |= lineMarks(hunk.Lines[left])
			}
			if right >= 0 {
				marks |= lineMarks(hunk.Lines[right])
			}
			data.rows = append(data.rows, diffRow{kind: kind, hunk: h, left: left, right: right, marks: marks})
		}
		data.hunks = append(data.hunks, len(data.rows))
		appendRow(diffRowHunk, -1, -1)
		lines := hunk.Lines
		for i := 0; i < len(lines); {
			if keep != nil && !keep[i] {
				i++
				continue
			}
			if !sideBySide {
				data.maxChars = max(data.maxChars, utf8.RuneCountInString(lines[i].Text))
				appendRow(diffRowUnified, i, -1)
				i++
				continue
			}
			switch lines[i].Kind {
			case model.DiffDeletion:
				start := i
				for i < len(lines) && lines[i].Kind == model.DiffDeletion {
					i++
				}
				middle := i
				for i < len(lines) && lines[i].Kind == model.DiffAddition {
					i++
				}
				for j := range max(middle-start, i-middle) {
					left, right := -1, -1
					if start+j < middle {
						left = start + j
					}
					if middle+j < i {
						right = middle + j
					}
					appendRow(diffRowSplit, left, right)
				}
				continue
			case model.DiffAddition:
				appendRow(diffRowSplit, -1, i)
			default:
				appendRow(diffRowSplit, i, i)
			}
			i++
		}
	}
	appendGap(len(diff.Hunks), len(diff.OldLines)+1, len(diff.NewLines)+1, prevVisible, false)
	// A bounded paint buffer keeps the rail cheap even for forced large diffs.
	data.overview = make([]diffMarks, min(len(data.rows), 1024))
	for i, row := range data.rows {
		data.overview[i*len(data.overview)/len(data.rows)] |= row.marks
	}
	return data
}

func diffGapRow(p theme.Palette, row diffRow, expansions *ui.Signal[map[int]gapExpansion], reveal func(int)) {
	expand := func() {
		next := maps.Clone(expansions.Peek())
		e := next[row.hunk]
		var head, tail int
		switch {
		case row.gapRemain <= 20:
			head = row.gapRemain
		case row.gapEdge == gapEdgeTop:
			tail = 20
		case row.gapEdge == gapEdgeBottom:
			head = 20
		default:
			head, tail = 10, 10
		}
		e.head += head
		e.tail += tail
		next[row.hunk] = e
		expansions.Set(next)
		line := 0
		if head+tail >= row.gapRemain {
			line = row.gapStart
		}
		reveal(line)
	}
	label := fmt.Sprintf("⋮ %d unchanged lines", row.gapRemain)
	tip := fmt.Sprintf("Click to expand unchanged lines (%d hidden)", row.gapRemain)
	ui.ButtonBase().Unselectable().Label(label).Tooltip(tip).OnClick(expand).
		Style(
			s.Width(s.Fill),
			s.Height(24),
			s.Padding(0, 10),
			s.Gap(6),
			s.Align(s.Center),
			s.Background(p.BgPane),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(p.BorderHairline),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgHover)),
			s.Pressed(s.Background(p.BgPressed)),
		).Children(func() {
		ui.Text(label).Style(s.MinWidth(0), s.TextColor(p.TextMuted), s.Font(theme.FontMono),
			s.FontSize(min(12, p.FontCaption)), s.SingleLine(true), s.Ellipsis("…"))
	})
}

func diffContextLine(p theme.Palette, split bool, diff *model.FileDiff, old, next int, opts diffLineOpts) {
	line := model.DiffLine{Kind: model.DiffContext, Text: diff.NewLines[next-1], OldLine: old, NewLine: next}
	if next <= len(diff.NewTokens) {
		line.Tokens = diff.NewTokens[next-1]
	}
	if !split {
		diffLineView(p, line, true, opts)
		return
	}
	left := line
	if old <= len(diff.OldTokens) {
		left.Tokens = diff.OldTokens[old-1]
	}
	diffSplitLineRow(p, &left, &line, opts)
}

func diffOverview(p theme.Palette, layout func() *diffRowLayout, scroll *ui.ScrollState, visible func() (int, int), jump func(int)) {
	rail := ui.Box().Label("Diff overview").Tooltip("Jump to a position in the diff").
		Style(s.Width(10), s.Height(s.Fill), s.NoShrink(true), s.Background(p.BgPane),
			s.BorderWidth(0, 0, 0, 1), s.BorderColor(p.BorderHairline), s.Cursor(s.CursorPointer)).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			marks := layout().overview
			for i, mark := range marks {
				if mark == 0 {
					continue
				}
				y := r.Y + min(max(0, r.H-2), float32(i)*r.H/float32(len(marks)))
				tick := ui.Rect{X: r.X + 1, Y: y, W: r.W - 2, H: 2}
				switch {
				case mark&markMove != 0:
					painter.Fill(tick, p.Accent.Alpha(.85), 0)
				case mark == markAddition|markDeletion:
					tick.W /= 2
					painter.Fill(tick, p.Removed.Alpha(.75), 0)
					tick.X += tick.W
					painter.Fill(tick, p.Added.Alpha(.75), 0)
				case mark&markAddition != 0:
					painter.Fill(tick, p.Added.Alpha(.75), 0)
				default:
					painter.Fill(tick, p.Removed.Alpha(.75), 0)
				}
			}
		})
	var thumbOverlay ui.Element
	rail.Children(func() {
		thumbOverlay = ui.Box().IgnoreInput(true).
			Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill)).
			Draw(func(painter *ui.Painter, r ui.Rect) {
				n := len(layout().rows)
				if visible != nil && n > 0 && r.H > 0 {
					first, last := visible()
					if last > first {
						y0 := r.Y + float32(first)*r.H/float32(n)
						y1 := r.Y + float32(min(last, n))*r.H/float32(n)
						thumbH := max(float32(14), y1-y0)
						if y0+thumbH > r.Y+r.H {
							y0 = max(r.Y, r.Y+r.H-thumbH)
						}
						thumb := ui.Rect{X: r.X + 1, Y: y0, W: max(1, r.W-2), H: min(r.H, thumbH)}
						painter.Fill(thumb, p.TextPrimary.Alpha(0.18), 2)
						painter.Border(thumb, p.TextPrimary.Alpha(0.28), 1, 2)
					}
				}
			})
	})
	dragging := false
	scrub := func(y float32) {
		h := rail.Bounds().H
		n := len(layout().rows)
		if n > 0 && h > 0 {
			jump(max(0, min(n-1, int(y/h*float32(n)))))
		}
	}
	rail.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			if e.Button == 0 {
				dragging = true
				scrub(e.Y)
			}
		case ui.PointerMove:
			if dragging {
				scrub(e.Y)
			}
		case ui.PointerRelease, ui.PointerCancel:
			dragging = false
		}
	})
	ui.Watch(layout, func(_, _ *diffRowLayout) {
		rail.Repaint()
		thumbOverlay.Repaint()
	})
	if scroll != nil {
		ui.Watch(func() [2]float32 { return [2]float32{scroll.Y(), scroll.MaxY()} }, func(_, _ [2]float32) {
			thumbOverlay.Repaint()
		})
	}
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
