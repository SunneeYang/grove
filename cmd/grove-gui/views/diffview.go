package views

import (
	"fmt"
	"maps"
	"math"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const defaultDiffContext = app.DefaultDiffContext

type diffContextState = app.DiffContextState
type diffFilters = app.DiffFilters
type gapExpansion = app.GapExpansion
type diffRowKind = app.DiffRowKind
type diffRow = app.DiffRow
type diffRowKey = app.DiffRowKey
type diffMarks = app.DiffMarks
type diffRowLayout = app.DiffRowLayout
type diffLowerCache = app.DiffLowerCache

const (
	gapEdgeMiddle = app.GapEdgeMiddle
	gapEdgeTop    = app.GapEdgeTop
	gapEdgeBottom = app.GapEdgeBottom

	diffRowHunk    = app.DiffRowHunk
	diffRowUnified = app.DiffRowUnified
	diffRowSplit   = app.DiffRowSplit
	diffRowGap     = app.DiffRowGap
	diffRowContext = app.DiffRowContext

	markAddition = app.MarkAddition
	markDeletion = app.MarkDeletion
	markMove     = app.MarkMove
)

// DiffView renders the right-hand hero diff canvas with sticky file header,
// large-file/binary protection, Unified/Side-by-Side modes, and ui.List
// window virtualization so only visible rows are built per frame.
func DiffView(p theme.Palette, vm ViewModel, act Actions) ui.Element {
	return diffView(p, vm, act, nil, ui.NewSignal(""), ui.NewSignal(0), nil, nil, nil)
}

func diffView(p theme.Palette, vm ViewModel, act Actions, read func() *ViewModel, tableSheet *ui.Signal[string], tableRaw *ui.Signal[int], gaps *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState], splitsOpt ...*SplitState) ui.Element {
	var splits *SplitState
	if len(splitsOpt) > 0 {
		splits = splitsOpt[0]
	}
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
			if isConflictedDiff(vm, diff) {
				conflictCompareView(p, vm, diff, act, read, splits)
				return
			}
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
				tableDiffView(p, vm, diff, act, read, tableSheet, tableRaw)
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
		adds, dels = app.CountDiffStats(diff)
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
		diffCtx = ui.NewSignal(diffContextState{Lines: defaultDiffContext})
	}
	filters := func() diffFilters {
		return diffFilters{Formatting: vm.HideFormatting, Comments: vm.IgnoreComments}
	}
	if read != nil {
		filters = ui.NewMemo(func() diffFilters {
			next := read()
			return diffFilters{Formatting: next.HideFormatting, Comments: next.IgnoreComments}
		}).Get
	}
	sideBySide := func() bool { return vm.SideBySide }
	if read != nil {
		sideBySide = ui.NewMemo(func() bool { return read().SideBySide }).Get
	}
	stageBlocked := func() bool {
		if read != nil {
			return changesWriteBlocked(read())
		}
		return changesWriteBlocked(&vm)
	}
	discardBlocked := func() bool {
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
			diffTextRows(p, vm, act, nav, display, enhanced != nil, gaps, diffCtx, finding, findQuery, findCurrent, sideBySide, stageBlocked, discardBlocked)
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
				lfsPointerCard(p, vm, diff.Path, old, next, act, discardBlocked)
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

type codeMeasure struct {
	w       float32
	maxCols int
}

type codeWidthTracker struct {
	charW       float32
	extraChars  int
	measured    *ui.Signal[codeMeasure]
	mountedW    map[ui.Element]codeMeasure
	pending     codeMeasure
	flushQueued bool
	staleLayout bool
	disposed    bool
	ctx         *ui.Context
}

func newCodeWidthTracker(charW float32, extraChars int) *codeWidthTracker {
	t := &codeWidthTracker{
		charW:      charW,
		extraChars: extraChars,
		measured:   ui.NewSignal(codeMeasure{}),
		mountedW:   map[ui.Element]codeMeasure{},
		ctx:        ui.Current(),
	}
	ui.OnCleanup(func() { t.disposed = true })
	return t
}

func (t *codeWidthTracker) maxMounted() codeMeasure {
	var keep codeMeasure
	for _, m := range t.mountedW {
		keep.w = max(keep.w, m.w)
		keep.maxCols = max(keep.maxCols, m.maxCols)
	}
	return keep
}

func (t *codeWidthTracker) queueFlush(recompute bool) {
	if t.disposed {
		return
	}
	if recompute {
		t.staleLayout = true
	}
	if t.flushQueued {
		return
	}
	t.flushQueued = true
	t.ctx.Post(func() {
		t.flushQueued = false
		if t.disposed {
			return
		}
		if t.staleLayout {
			t.staleLayout = false
			t.pending = t.maxMounted()
		}
		if t.pending != t.measured.Peek() {
			t.measured.Set(t.pending)
		}
	})
}

func (t *codeWidthTracker) widthFor(m codeMeasure, maxCols int) float32 {
	// Once the widest estimated line has been measured, trust real shaped glyph width to avoid both clipping and overscroll.
	if m.maxCols >= maxCols && (m.w > 0 || maxCols == 0) {
		return m.w
	}
	return max(float32(maxCols+t.extraChars)*t.charW, m.w)
}

func (t *codeWidthTracker) width(maxCols int) float32 {
	return t.widthFor(t.measured.Get(), maxCols)
}

func (t *codeWidthTracker) peekWidth(maxCols int) float32 {
	cur := t.measured.Peek()
	return t.widthFor(codeMeasure{w: max(cur.w, t.pending.w), maxCols: max(cur.maxCols, t.pending.maxCols)}, maxCols)
}

func (t *codeWidthTracker) resetLayout() {
	t.staleLayout = true
	t.pending = t.maxMounted()
	if t.pending != t.measured.Peek() {
		t.measured.Set(t.pending)
	}
}

func (t *codeWidthTracker) observe(el ui.Element, w float32, text string) {
	entry := codeMeasure{w: float32(math.Ceil(float64(w))), maxCols: app.DiffDisplayCols(text)}
	t.mountedW[el] = entry
	ui.OnCleanup(func() {
		prev, ok := t.mountedW[el]
		delete(t.mountedW, el)
		if ok && t.staleLayout && (prev.w >= t.pending.w || prev.maxCols >= t.pending.maxCols) {
			t.queueFlush(true)
		}
	})
	if entry.w > t.pending.w || entry.maxCols > t.pending.maxCols {
		t.pending.w = max(t.pending.w, entry.w)
		t.pending.maxCols = max(t.pending.maxCols, entry.maxCols)
		t.queueFlush(false)
	}
}

func diffTextRows(p theme.Palette, vm ViewModel, act Actions, nav *diffHunkNav, display *diffDisplay, enhancing bool, expansions *ui.Signal[map[int]gapExpansion], diffCtx *ui.Signal[diffContextState], finding *ui.Signal[bool], findQuery *ui.Signal[string], findCurrent *ui.Signal[int], sideBySide, stageBlocked, discardBlocked func() bool) {
	layout := ui.NewMemo(func() *diffRowLayout {
		return app.FlattenDiffRows(display.current(), sideBySide(), display.filters(), diffCtx.Get(), expansions.Get())
	})
	lowerCache := ui.NewMemo(func() *diffLowerCache {
		if !finding.Get() {
			return nil
		}
		return app.BuildDiffLowerCache(display.current())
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
		rows := layout.Get().Rows
		var hits []int
		for i, r := range rows {
			if app.DiffRowMatchesLower(cache, r, q) {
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
	diffDiscardHunkDialog(p, vm, display.current, discardOpen, &discardTarget, act, discardBlocked)

	type layoutMeta struct {
		hunks   int
		hasGaps bool
	}
	ui.Watch(func() layoutMeta {
		l := layout.Get()
		return layoutMeta{hunks: len(l.Hunks), hasGaps: l.GapCount > 0}
	}, func(m, _ layoutMeta) {
		nav.count.Set(m.hunks)
		nav.active.Set(min(nav.active.Peek(), max(0, m.hunks-1)))
		nav.hasGaps.Set(m.hasGaps)
	})
	ui.DynamicOn(func() bool { return len(layout.Get().Rows) == 0 }, func(empty bool) {
		if empty {
			cur := ui.Untrack(display.current)
			title, detail := "No textual diff", "File has no line changes to display."
			if isConflictedDiff(vm, cur) {
				title, detail = "Conflict has no textual diff", "File may be deleted or identical to one side. Use Ours, Use Theirs, or Mark Resolved above."
			} else if len(cur.Hunks) > 0 {
				title, detail = "All changes hidden", "Use Fmt or Cmt to show filtered changes."
			}
			EmptyState(p, title, detail)
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Align(s.Stretch), s.Overflow(s.Clip)).Children(func() {
			scroll := ui.NewScrollState()
			splitScroll := ui.NewScrollState()
			splitX := ui.NewSignal(float32(0))
			extraChars := 0
			if vm.ShowInvisibles {
				extraChars = 4
			}
			widths := newCodeWidthTracker(p.DiffCharWidth, extraChars)
			codeWidth := func() float32 {
				return widths.width(layout.Get().MaxChars)
			}
			// Matches diffSplitCell chrome (gutter + 1px hairline + 2px bar + 14px sign) plus trailing room.
			splitSideWidth := func() float32 {
				return p.GutterColWidth + 40 + codeWidth()
			}
			// Include finding in the row key so closed-FindBar scrolling mounts zero
			// overlay/group nodes per row while toggling FindBar remounts only visible rows.
			type diffRowFindKey struct {
				key     diffRowKey
				finding bool
			}
			var list *ui.ListElement[diffRow, diffRowFindKey]
			setSplitX := func(next float32) bool {
				maxX := ui.Untrack(splitScroll.MaxX) / 2
				if list != nil && list.Bounds().W > 0 {
					sideW := p.GutterColWidth + 40 + widths.peekWidth(layout.Peek().MaxChars)
					maxX = max(0, sideW-(list.Bounds().W-1)/2)
				}
				next = max(0, min(next, maxX))
				if next == splitX.Peek() {
					return false
				}
				splitX.Set(next)
				splitScroll.ScrollTo(next*2, 0)
				return true
			}
			ui.Watch(layout.Get, func(_, _ *diffRowLayout) { widths.resetLayout() })
			ui.Watch(splitScroll.X, func(x, _ float32) { splitX.Set(x / 2) })
			ui.Watch(splitScroll.MaxX, func(mx, _ float32) {
				if half := mx / 2; splitX.Peek() > half {
					splitX.Set(half)
				}
			})
			ui.Watch(sideBySide, func(_, _ bool) {
				splitX.Set(0)
				splitScroll.ScrollTo(0, 0)
			})
			lineOpts := diffLineOpts{wordWrap: vm.WordWrap, showInvisibles: vm.ShowInvisibles}
			if !vm.WordWrap {
				lineOpts.scrollX = splitX.Get
				lineOpts.codeMinW = codeWidth
				lineOpts.onCodeWidth = widths.observe
			}
			var rawLines map[ui.Element]invisibleLine
			if vm.ShowInvisibles {
				rawLines = make(map[ui.Element]invisibleLine)
				lineOpts.onInvisible = func(el ui.Element, inv invisibleLine) {
					rawLines[el] = inv
					ui.OnCleanup(func() { delete(rawLines, el) })
				}
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
				box := ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
					OnScroll(func(ev ui.ScrollEvent) bool {
						if vm.WordWrap {
							return false
						}
						dx, dy := ev.DX, ev.DY
						if ev.Mods&ui.Shift != 0 && dx == 0 {
							dx, dy = dy, 0
						}
						if !sideBySide() {
							// MyGo's virtual.scroll prefers any non-zero dx over dy; keep vertical-dominant jitter on dy.
							if ev.Mods&ui.Shift == 0 && dx != 0 && dy != 0 && max(dx, -dx) < max(dy, -dy) && list != nil {
								list.ScrollBy(dy)
								return true
							}
							return false
						}
						if dx == 0 || max(dx, -dx) < max(dy, -dy) {
							return false
						}
						return setSplitX(splitX.Peek() + dx)
					}).
					OnKey(func(k ui.KeyEvent) bool {
						if !sideBySide() || vm.WordWrap || k.Mods != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyLeft:
							return setSplitX(splitX.Peek() - 40)
						case ui.KeyRight:
							return setSplitX(splitX.Peek() + 40)
						}
						return false
					})
				box.Children(func() {
					list = ui.List(func() []diffRow {
						_ = finding.Get()
						return layout.Get().Rows
					}, func(r diffRow) diffRowFindKey {
						return diffRowFindKey{key: r.Key(), finding: finding.Peek()}
					}, func(r diffRow, lr ui.ListRow) {
						if r.Kind == diffRowGap {
							diffGapRow(p, r, expansions, func(line int) {
								for i, row := range layout.Get().Rows {
									if row.Hunk != r.Hunk {
										continue
									}
									if row.Kind == diffRowGap || row.Kind == diffRowContext && row.Right == line {
										list.ScrollTo(i, s.Center)
										return
									}
								}
							})
							return
						}
						renderRow := func(current *model.FileDiff) {
							switch r.Kind {
							case diffRowHunk:
								diffHunkHeaderRowWithDiscard(p, vm, current.Status, current.Hunks[r.Hunk], act, onDiscard, stageBlocked, discardBlocked)
							case diffRowContext:
								diffContextLine(p, r.Split, current, r.Left, r.Right, lineOpts)
							case diffRowUnified:
								diffLineView(p, current.Hunks[r.Hunk].Lines[r.Left], true, lineOpts)
							case diffRowSplit:
								lines := current.Hunks[r.Hunk].Lines
								var left, right *model.DiffLine
								if r.Left >= 0 {
									left = &lines[r.Left]
								}
								if r.Right >= 0 {
									right = &lines[r.Right]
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
						if finding.Peek() && r.Kind != diffRowHunk {
							ui.Box().IgnoreInput(true).Style(
								s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill),
								s.Background(func() s.Color {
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
						return float64(2*p.GutterColWidth + 40 + codeWidth())
					})
					list.TrackScroll(scroll)
					// Selectable+Focusable lives on list so Tab reaches read-only diffs and MyGo's scrollKey scrolls list in Unified without blocking selection inside it.
					list.Selectable().Focusable().FocusRing(false)
					if vm.ShowInvisibles {
						list.CopyData(func(parts []ui.SelectedText) transfer.Data {
							return transfer.TextData(copyInvisibleSelection(parts, rawLines))
						})
					}
					list.Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
				})
				ui.Show(func() bool { return sideBySide() && !vm.WordWrap }, func() {
					// Full-width spacer of 2*side+1 gives maxX = 2*(side - halfView), keeping thumb ratio exact without moving the center divider.
					ui.ScrollView().Label("Horizontal diff scrollbar").
						OnScroll(func(ev ui.ScrollEvent) bool {
							dx := ev.DX
							if ev.Mods&ui.Shift != 0 && dx == 0 {
								dx = ev.DY
							}
							if dx == 0 {
								return false
							}
							return setSplitX(splitX.Peek() + dx)
						}).
						Style(
							s.Width(s.Fill),
							s.Height(func() float32 {
								if splitScroll.MaxX() > 0.5 {
									return 10
								}
								return 0
							}),
							s.NoShrink(true),
							s.Overflow(s.ScrollX),
							s.Background(p.BgCanvas),
						).
						ScrollbarAxes(true, false).
						KeepScrollbars(true).
						TrackScroll(splitScroll).
						Children(func() {
							ui.Box().Style(s.Width(func() float32 { return 2*splitSideWidth() + 1 }), s.Height(1), s.NoShrink(true))
						})
				})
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
				if hunks := layout.Get().Hunks; i < len(hunks) {
					list.ScrollTo(hunks[i], s.Start)
				}
			}
			diffOverview(p, layout.Get, scroll, list.Visible, func(i int) {
				data := layout.Get()
				list.ScrollTo(i, s.Start)
				h := 0
				for j, row := range data.Hunks {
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
			s.Width(436),
			s.MaxWidth(s.Fill),
			modalPanelChrome(func() theme.Palette { return p }),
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
			dialogHeader(p, "Discard Hunk?", "", toneDanger, vecWarnTriangle, false, cancel)
			ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 18, 20), s.Gap(12)).Children(func() {
				dialogTargetCard(p, func() {
					if path != "" {
						ui.Text(path).Tooltip(path).Style(s.Font(theme.FontMono), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
							s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					}
					ui.Text(header).Tooltip(header).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
						s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
				dialogNote(p, "Reverts this hunk to the index. This cannot be undone.")
			})
			HairlineH(p)
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Gap(8), s.Justify(s.End), s.Align(s.Center), s.Background(modalFooterBg(p))).Children(func() {
				modalActionButton(p, "Cancel", BtnSecondary, false, cancel)
				actionButton(func() theme.Palette { return p }, "Discard Hunk", func() ButtonVariant { return BtnDangerPrimary }, blocked, confirm).
					Style(s.Height(max(28, p.SearchHeight+4)), s.Padding(0, 13)).AutoFocus()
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
							func() bool {
								return blocked() || vm.LFSDiffLocalPresence == LFSLocalDownloaded || act.LFSPullFile == nil
							},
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
		return !st.FullFile && st.Lines <= 0
	}
	moreDisabled := func() bool {
		if diffCtx == nil || nav.count.Get() == 0 {
			return true
		}
		st := diffCtx.Get()
		if st.FullFile {
			return true
		}
		return st.Lines >= defaultDiffContext && !nav.hasGaps.Get()
	}
	fullDisabled := func() bool {
		if diffCtx == nil {
			return true
		}
		st := diffCtx.Get()
		if st.FullFile {
			return false
		}
		if nav.count.Get() == 0 {
			return true
		}
		return !nav.hasGaps.Get() && !(hasSources() && st.Lines < defaultDiffContext)
	}
	fullActive := func() bool { return diffCtx != nil && diffCtx.Get().FullFile }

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
				if st.FullFile {
					st.FullFile = false
				} else {
					st.Lines = app.PrevContextLines(st.Lines)
				}
				diffCtx.Set(st)
			}, vecContextLess)
		diffIconToggle(p, "Show more context lines", "Show more context lines",
			func() bool { return false }, moreDisabled, func() {
				st := diffCtx.Peek()
				if !st.FullFile {
					st.Lines = app.NextContextLines(st.Lines)
					diffCtx.Set(st)
				}
			}, vecContextMore)
		diffIconToggle(p, "Show entire file", "Show entire file",
			fullActive, fullDisabled, func() {
				st := diffCtx.Peek()
				st.FullFile = !st.FullFile
				if !st.FullFile {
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
	button := ui.ButtonBase().Label(tip).Tooltip(tip+" — click to copy path").OnClick(func() {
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

func isConflictedDiff(vm ViewModel, diff *model.FileDiff) bool {
	if diff == nil || vm.MiddleTab != TabChanges || vm.SelectedStash != nil {
		return false
	}
	return diff.Conflict != nil || vm.IsConflicted(model.FileChange{Path: diff.Path, Status: diff.Status})
}

func paletteConst(p theme.Palette) func() theme.Palette {
	return func() theme.Palette { return p }
}

func diffHunkHeaderRowWithDiscard(p theme.Palette, vm ViewModel, status string, hunk model.DiffHunk, act Actions, onDiscard func(model.DiffHunk), blocked ...func() bool) {
	stageBlocked := func() bool {
		if len(blocked) > 0 && blocked[0] != nil {
			return blocked[0]()
		}
		return changesWriteBlocked(&vm)
	}
	discardBlocked := func() bool {
		if len(blocked) > 1 && blocked[1] != nil {
			return blocked[1]()
		}
		if len(blocked) > 0 && blocked[0] != nil {
			return blocked[0]()
		}
		return actionsBlocked(&vm)
	}
	conflicted := vm.IsConflicted(model.FileChange{Path: vm.SelectedFilePath, Status: status})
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
		if vm.MiddleTab == TabChanges && vm.SelectedStash == nil && !conflicted {
			h := hunk
			if act.StageHunk != nil {
				if vm.SelectedFileStaged {
					HunkActionPill(p, "Unstage Hunk", false, func() { act.StageHunk(h, true) }).Disabled(stageBlocked)
				} else {
					HunkActionPill(p, "Stage Hunk", false, func() { act.StageHunk(h, false) }).Disabled(stageBlocked)
				}
			}
			if !vm.SelectedFileStaged && act.DiscardHunk != nil && onDiscard != nil && status != "?" {
				HunkActionPill(p, "Discard Hunk", true, func() { onDiscard(h) }).Disabled(discardBlocked)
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
		)
		if opts.wordWrap || opts.scrollX == nil {
			codeStyle = s.Of(codeStyle, s.Grow(1), s.MinWidth(0))
			if !opts.wordWrap {
				codeStyle = s.Of(codeStyle, s.NoWrap(true))
			}
			renderDiffCode(p, *line, codeStyle, opts)
			return
		}
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			el := renderDiffCode(p, *line, s.Of(codeStyle, s.NoWrap(true)), opts)
			// Keep the translated box at least full code width so MyGo's paint clip check never culls it past one viewport.
			el.Style(s.Grow(1), s.NoShrink(true), s.MinWidth(opts.codeMinW), s.Left(func() float32 { return -opts.scrollX() }))
		})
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
				col += app.DiffRuneCols(r)
			}
		}
		flush()
	}
	spans = append(spans, ui.Span{Text: "¶", Style: s.TextColor(muted)})
	runeMap = append(runeMap, -1)
	return spans, invisibleLine{raw: raw, runeMap: runeMap}
}

func diffGapRow(p theme.Palette, row diffRow, expansions *ui.Signal[map[int]gapExpansion], reveal func(int)) {
	expand := func() {
		next := maps.Clone(expansions.Peek())
		e := next[row.Hunk]
		var head, tail int
		switch {
		case row.GapRemain <= 20:
			head = row.GapRemain
		case row.GapEdge == gapEdgeTop:
			tail = 20
		case row.GapEdge == gapEdgeBottom:
			head = 20
		default:
			head, tail = 10, 10
		}
		e.Head += head
		e.Tail += tail
		next[row.Hunk] = e
		expansions.Set(next)
		line := 0
		if head+tail >= row.GapRemain {
			line = row.GapStart
		}
		reveal(line)
	}
	label := fmt.Sprintf("⋮ %d unchanged lines", row.GapRemain)
	tip := fmt.Sprintf("Click to expand unchanged lines (%d hidden)", row.GapRemain)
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
			marks := layout().Overview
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
				n := len(layout().Rows)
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
		n := len(layout().Rows)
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
