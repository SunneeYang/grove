package views

import (
	"cmp"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func historyHeader(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) {
	type filters struct {
		palette       theme.Palette
		file, compare string
		count         int
		more          bool
	}
	stageHeader(palette, 8).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() filters {
				vm := read()
				key := filters{palette: palette(), file: vm.CommitFileFilter, count: len(vm.Commits), more: vm.HasMoreCommits}
				if vm.CompareCommitHash != "" {
					key.compare = "Compare " + vm.CompareLabelA + " ↔ " + vm.CompareLabelB
				}
				return key
			}, func(key filters) {
				p := key.palette
				if key.file == "" && key.compare == "" {
					ui.Text("ALL COMMITS").Style(
						s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.LetterSpacing(0.6),
						s.TextColor(p.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"),
					)
				} else {
					if key.file != "" {
						fileHistoryChip(p, key.file, act.ClearCommitFileFilter)
					}
					if label := key.compare; label != "" {
						ui.ButtonBase().Label("Clear comparison").Tooltip(label).OnClick(act.ClearCompare).
							Style(s.Height(max(22, p.SearchHeight-2)), s.Padding(0, 6), s.Gap(4), s.Radius(4), s.Align(s.Center),
								s.Background(p.AccentSubtle), s.BorderWidth(1), s.BorderColor(p.BorderFocus), s.MaxWidth(240), s.MinWidth(64), s.Shrink(1)).
							Children(func() {
								ui.Text(label).Style(s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
									s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"))
								vecClose(p.Accent)
							})
					}
				}
				if key.count > 0 {
					countLabel := fmt.Sprintf("%d commits", key.count)
					if key.count == 1 && !key.more {
						countLabel = "1 commit"
					} else if key.more {
						countLabel = fmt.Sprintf("%d+ commits", key.count)
					}
					Badge(p, countLabel, p.TextMuted, p.BgControl)
				}
			})
		})
		commitSearch(read, palette, act, splits, visible)
	})
}

func commitSearch(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) {
	search, changed := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.CommitSearch, vm.InputEdits.CommitSearch}
	}, act.SetCommitSearch)
	tip := func() string {
		return ResolveShortcutsFor(read()).TooltipWithShortcut("Search Commits or SHA", CmdSearchCommits)
	}
	ui.SearchField(search).Placeholder("Message or SHA…").OnChange(changed).
		OnTextKey(func(key ui.TextKey) bool {
			if key.Key != ui.KeyEscape || key.Mods != 0 || key.Text() != "" {
				return false
			}
			splits.focusTarget.Set(searchFocus{})
			return true
		}).Label("Filter commit history").Tooltip(tip).
		FocusBind(splits.focusTarget, searchFocus{focusCommits, visible}).
		Style(
			s.Width(func() s.Length { return s.Px(min(260, max(170, palette().FontBodySm*14))) }),
			s.MinWidth(120), s.Shrink(1),
			s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.MinHeight(0),
			s.Padding(func() s.Edges {
				if search.Get() == "" {
					return s.Pad(0, 8, 0, 26)
				}
				return s.Pad(0, 24, 0, 26)
			}),
			s.FontSize(func() float32 { return palette().FontCaption }), s.Radius(theme.RadiusMd),
			s.Background(func() s.Color { return palette().BgInput }),
		)
}

func stageHeader(palette func() theme.Palette, gap float32) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SubHeaderHeight) }),
		s.Padding(0, 10), s.Gap(gap), s.Align(s.Center), s.NoShrink(true),
		s.Background(func() s.Color { return palette().BgPane }), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(func() s.Color { return palette().BorderHairline }))
}

func fileHistoryChip(p theme.Palette, file string, clear func()) {
	tip := "Filtering history by " + file + " — click to clear"
	ui.ButtonBase().Label("Clear file history filter").Tooltip(tip).OnClick(clear).
		Style(s.Height(max(22, p.SearchHeight-2)), s.Padding(0, 6), s.Gap(4), s.Radius(4), s.Background(p.AccentSubtle),
			s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.35)), s.MaxWidth(168), s.MinWidth(76), s.Shrink(1), s.Align(s.Center)).
		Children(func() {
			ui.Text("File: "+path.Base(file)).Style(s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
				s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"))
			vecClose(p.Accent)
		})
}

func graphColumnWidth(maxLanes int) float32 {
	return min(theme.CommitGraphMaxWidth, max(theme.CommitGraphMinWidth, float32(maxLanes)*theme.CommitGraphLanePitch+16))
}

type branchRefSet struct {
	list    []model.BranchInfo
	remotes map[string]struct{}
}

func remoteBranchSet(branches []model.BranchInfo) map[string]struct{} {
	if len(branches) == 0 {
		return nil
	}
	remotes := make(map[string]struct{})
	for _, b := range branches {
		if b.IsRemote {
			remotes[b.Name] = struct{}{}
		}
	}
	return remotes
}

func HistoryGraph(read func() *ViewModel, palette func() theme.Palette, act Actions, scroll *listScroll) {
	width := func() s.Length {
		return s.Px(max(graphColumnWidth(read().CommitMaxLanes), palette().FontCaption*4.2))
	}
	var lastBranchRev uint64
	var lastBranchSet *branchRefSet
	branches := ui.NewMemoFunc(func() *branchRefSet {
		vm := read()
		if vm.RefsRevision != 0 && vm.RefsRevision == lastBranchRev && lastBranchSet != nil {
			return lastBranchSet
		}
		next := &branchRefSet{list: vm.Branches, remotes: remoteBranchSet(vm.Branches)}
		lastBranchRev, lastBranchSet = vm.RefsRevision, next
		return next
	}, func(a, b *branchRefSet) bool {
		if a == b {
			return true
		}
		return slices.Equal(a.list, b.list)
	})
	type rows struct {
		revision uint64
		items    []model.CommitItem
	}
	commits := ui.NewMemoFunc(func() rows {
		vm := read()
		return rows{vm.CommitsRevision, vm.Commits}
	}, func(a, b rows) bool {
		if a.revision != 0 && b.revision != 0 {
			return a.revision == b.revision
		}
		return reflect.DeepEqual(a.items, b.items)
	})
	container := ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...)
	size := container.Size()
	authorWidth := func() float32 {
		if w := size.Get().Width; w > 0 && w < 640 {
			if w < 460 {
				return 0
			}
			return 84
		}
		return palette().AuthorColWidth
	}
	dateWidth := func() float32 {
		if w := size.Get().Width; w > 0 && w < 640 {
			return 104
		}
		return palette().DateColWidth
	}
	container.Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) {
			ui.Row().Style(
				s.Width(s.Fill), s.Height(p.CommitRowHeight), s.NoShrink(true), s.Padding(0, 10, 0, 6), s.Gap(8), s.Align(s.Center),
				s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				for _, col := range []struct {
					label string
					attrs []s.Attr
				}{
					{"GRAPH", []s.Attr{s.Width(width), s.NoShrink(true), s.Margin(0, -2, 0, 0)}},
					{"COMMIT", []s.Attr{s.Grow(1), s.MinWidth(0)}},
					{"AUTHOR", []s.Attr{s.Width(func() s.Length { return s.Px(authorWidth()) }), s.NoShrink(true)}},
					{"HASH", []s.Attr{s.Width(p.HashColWidth), s.NoShrink(true)}},
					{"DATE", []s.Attr{s.Width(func() s.Length { return s.Px(dateWidth()) }), s.NoShrink(true), s.TextAlign(s.End)}},
				} {
					ui.Text(col.label).Hidden(func() bool { return col.label == "AUTHOR" && authorWidth() == 0 }).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextMuted),
						s.LetterSpacing(0.5), s.SingleLine(true)).Style(col.attrs...)
				}
			})
		})

		ctx := ui.Current()
		var list *ui.ListElement[model.CommitItem, string]
		listBox := ui.Column().Focusable().FocusRing(false).Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
			OnKey(func(key ui.KeyEvent) bool {
				if ctx.FocusTakesText() {
					return false
				}
				vm := read()
				if workspaceModalOpen(vm) {
					return false
				}
				items := commits.Get().items
				switch {
				case key.Mods == ui.Cmd && key.Key == ui.KeyC && vm.SelectedCommitHash != "":
					ctx.WriteClipboard(vm.SelectedCommitHash)
					if act.ShowCommitCopied != nil {
						act.ShowCommitCopied(shortHash(vm.SelectedCommitHash, 7))
					}
					return true
				case key.Mods == 0 && (key.Key == ui.KeyUp || key.Key == ui.KeyDown) && len(items) > 0 && act.SelectCommit != nil:
					cur := slices.IndexFunc(items, func(c model.CommitItem) bool { return c.Hash == vm.SelectedCommitHash })
					var next int
					if cur < 0 {
						if key.Key == ui.KeyUp {
							next = len(items) - 1
						} else {
							next = 0
						}
					} else if key.Key == ui.KeyUp {
						next = max(0, cur-1)
					} else {
						next = min(len(items)-1, cur+1)
					}
					act.SelectCommit(items[next].Hash)
					if list != nil {
						list.ScrollTo(next, 0)
					}
					return true
				}
				return false
			})
		activePane := ui.NewMemo(func() bool { return ctx.WindowActive().Get() && listBox.FocusWithin() }).Get
		now := time.Now()
		listBox.Children(func() {
			list = ui.List(func() []model.CommitItem { return commits.Get().items }, func(c model.CommitItem) string { return c.Hash },
				func(c model.CommitItem, _ ui.ListRow) {
					commitGraphRowWithRemotes(palette, c, now, width, authorWidth, dateWidth, act, branches.Get, read, activePane)
				}).
				RowHeight(ui.Untrack(palette).CommitRowHeight).Overscan(14).NearEnd(25).
				EndReached(func(int) { safeCall(act.LoadMoreCommits) }).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0),
					s.Background(func() s.Color { return palette().BgCanvas }))
			ui.Watch(func() float32 { return palette().CommitRowHeight }, func(h, _ float32) { list.RowHeight(h) })
			type reveal struct {
				target, selected, jump string
				seq                    uint64
			}
			firstJump := true
			ui.Watch(func() reveal {
				vm := read()
				return reveal{vm.SelectedWorktreePath, vm.SelectedCommitHash, vm.ScrollToCommitHash, vm.ScrollToCommitSeq}
			}, func(value, previous reveal) {
				if value.target != previous.target {
					firstJump = true
					list.ScrollTo(0, s.Start)
				}
				hash, align := value.selected, s.Alignment(0)
				if value.seq != previous.seq && value.jump != "" {
					hash, align = value.jump, s.Center
				}
				if i := slices.IndexFunc(read().Commits, func(c model.CommitItem) bool { return c.Hash == hash }); i >= 0 {
					if align == s.Center {
						if firstJump {
							list.ScrollTo(i, s.Center)
						} else {
							list.ScrollTo(i, s.Center, ui.Smooth)
						}
						firstJump = false
					} else if value.selected != previous.selected {
						list.ScrollTo(i, 0)
					}
				}
			})
			initial := ui.Untrack(read)
			rememberListScroll(list, scroll, initial.SelectedWorktreePath+"\x00"+initial.CommitSearch+"\x00"+initial.CommitFileFilter)
		})
		type footer struct {
			palette theme.Palette
			count   int
			more    bool
		}
		ui.DynamicOn(func() footer {
			vm := read()
			return footer{palette(), len(vm.Commits), vm.HasMoreCommits}
		}, func(key footer) {
			if !key.more && key.count > 0 {
				return
			}
			p := key.palette
			ui.Row().Style(
				s.Width(s.Fill), s.Height(p.InspectorBarHeight), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(6),
				s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				label := fmt.Sprintf("Showing %d commits", key.count)
				if key.count == 0 {
					label = "No commits"
				}
				telemetryNum(p, label, p.TextMuted)
				if key.more {
					ActionButton(p, "Load More", BtnSecondary, false, act.LoadMoreCommits).Style(s.Height(p.SearchHeight - 3))
				}
			})
		})
	})
}

func commitGraphRow(palette func() theme.Palette, c model.CommitItem, width func() s.Length, authorWidth, dateWidth func() float32, act Actions, branches func() *[]model.BranchInfo, read func() *ViewModel, activePane ...func() bool) {
	now := time.Now()
	commitGraphRowWithRemotes(palette, c, now, width, authorWidth, dateWidth, act, func() *branchRefSet {
		list := *branches()
		return &branchRefSet{list: list, remotes: remoteBranchSet(list)}
	}, read, activePane...)
}

func commitGraphRowWithRemotes(palette func() theme.Palette, c model.CommitItem, now time.Time, width func() s.Length, authorWidth, dateWidth func() float32, act Actions, branches func() *branchRefSet, read func() *ViewModel, activePane ...func() bool) {
	endpoint := func() string {
		vm := read()
		if vm.CompareCommitHash != "" {
			if vm.SelectedCommitHash == c.Hash {
				return "A"
			}
			if vm.CompareCommitHash == c.Hash {
				return "B"
			}
		}
		return ""
	}
	selected := func() bool { return read().SelectedCommitHash == c.Hash || endpoint() != "" }
	active := func() bool { return paneActive(activePane...) }
	background := func(hover bool) s.Color {
		p := palette()
		switch {
		case endpoint() != "":
			return p.CompareBg.Over(p.BgCanvas)
		case selected():
			if active() {
				return p.BgSelected.Over(p.BgCanvas)
			}
			return p.BgSelectedInactive.Over(p.BgCanvas)
		case hover:
			return p.BgHover.Over(p.BgCanvas)
		default:
			return p.BgCanvas
		}
	}
	ctx := ui.Current()
	hovered := ui.NewSignal(false)
	activated := false
	row := ui.ButtonBase().AccessSelected(selected).
		Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().CommitRowHeight) }), s.Padding(0, 10, 0, 6), s.Gap(8),
			s.Align(s.Center), s.Background(func() s.Color { return background(hovered.Get()) }), s.Cursor(s.CursorPointer)).
		OnHover(hovered.Set).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			activated = doubleClick(ev)
			if activated && act.ActivateCommit != nil {
				act.ActivateCommit(c)
			}
		}
	}).OnClick(func() {
		if activated {
			activated = false
			return
		}
		if ctx.Modifiers()&(ui.Shift|ui.Cmd) != 0 && act.CompareSelectCommit != nil {
			act.CompareSelectCommit(c.Hash)
		} else if act.SelectCommit != nil {
			act.SelectCommit(c.Hash)
		}
	})
	copySHA := copyCommit(c.Hash, act)
	copyMessage := copyValue(strings.TrimSpace(c.Subject+"\n\n"+c.Body), "commit message", act)
	row.ContextMenu(func(m *ui.Menu) {
		vm := read()
		blocked := actionsBlocked(vm)
		current := checkedOutBranch(*vm)
		open := func(kind ActionKind) { act.OpenActionDialog(ActionDialog{Kind: kind, Commit: c, Base: c.Hash}) }
		m.Item("Checkout Commit…").Disabled(blocked || act.ActivateCommit == nil).OnClick(func() { act.ActivateCommit(c) })
		m.Item("Compare with Selected").Disabled(vm.SelectedCommitHash == "" || vm.SelectedCommitHash == c.Hash || act.CompareSelectCommit == nil).
			OnClick(func() { act.CompareSelectCommit(c.Hash) })
		m.Separator()
		m.Item("Cherry-Pick Commit…").Disabled(blocked || (act.OpenActionDialog == nil && act.CherryPickCommit == nil)).
			OnClick(func() {
				if act.OpenActionDialog != nil {
					open(ActionCherryPick)
				} else {
					act.CherryPickCommit(c.Hash)
				}
			})
		m.Item("Revert Commit…").Disabled(blocked || (act.OpenActionDialog == nil && act.RevertCommit == nil)).
			OnClick(func() {
				if act.OpenActionDialog != nil {
					open(ActionRevert)
				} else {
					act.RevertCommit(c.Hash)
				}
			})
		m.Item("Reset '" + cmp.Or(current, "HEAD") + "' to Here…").Disabled(blocked || current == "" || act.OpenActionDialog == nil).
			OnClick(func() { open(ActionReset) })
		m.Separator()
		m.Item("New Branch Here…").Disabled(blocked || act.OpenActionDialog == nil).OnClick(func() { open(ActionNewBranch) })
		m.Item("Create Tag Here…").Disabled(blocked || act.OpenActionDialog == nil).OnClick(func() { open(ActionCreateTag) })
		m.Separator()
		m.Item("Copy Commit SHA").OnClick(copySHA)
		m.Item("Copy Commit Message").OnClick(func() {
			if c.HasBody && c.Body == "" && act.CopyCommitMessage != nil {
				act.CopyCommitMessage(c.Hash, ctx.WriteClipboard)
			} else {
				copyMessage()
			}
		})
	})
	row.Children(func() {
		graph := ui.Box().Style(s.Width(width), s.Height(func() s.Length { return s.Px(palette().CommitRowHeight) }),
			s.NoShrink(true), s.Margin(0, -2, 0, 0)).Draw(func(painter *ui.Painter, r ui.Rect) {
			if c.Graph != nil {
				pitch := theme.CommitGraphLanePitch
				if vm := read(); vm.CommitMaxLanes > 1 && (vm.CommitSearch != "" || vm.CommitFileFilter != "") {
					pitch = min(pitch, (r.W-20)/float32(vm.CommitMaxLanes-1))
				}
				paintCommitGraph(painter, r, c.Graph, pitch, background(hovered.Get()), palette().GraphLanes)
			}
		})
		ui.Watch(func() s.Color { return background(hovered.Get()) }, func(_, _ s.Color) { graph.Repaint() })
		type appearance struct {
			palette  theme.Palette
			endpoint string
			branches *branchRefSet
		}
		ui.DynamicOn(func() appearance {
			return appearance{palette(), endpoint(), branches()}
		}, func(key appearance) {
			p, badge := key.palette, key.endpoint

			if badge != "" {
				compareBadge(p, badge)
			}
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center), s.Overflow(s.Clip)).
				Children(func() {
					commitRefPillsWithRemotes(p, c, key.branches.remotes, false)
					weight, color := s.Medium, p.TextPrimary
					if c.Graph != nil && c.Graph.IsHead {
						weight = s.Semibold
					} else if strings.HasPrefix(c.Subject, "Merge ") {
						weight, color = s.Regular, p.TextSecondary
					}
					ui.Row().Style(s.Basis(0), s.Grow(1), s.MinWidth(28), s.Gap(4), s.Align(s.Center), s.Overflow(s.Clip)).
						Children(func() {
							ui.Text(c.Subject).TooltipTruncated().Style(s.Shrink(100), s.MinWidth(28), s.FontSize(p.FontBodySm), s.FontWeight(weight),
								s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"))
							if c.HasBody || strings.TrimSpace(c.Body) != "" {
								ui.Text("↩").Tooltip("Commit has a message body").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.NoShrink(true))
							}
						})
				})
			ui.Text(c.Author).TooltipTruncated().Hidden(func() bool { return authorWidth() == 0 }).
				Style(s.Width(func() s.Length { return s.Px(authorWidth()) }), s.NoShrink(true), s.FontSize(p.FontCaption),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(commitShortHash(c)).Style(s.Width(p.HashColWidth), s.NoShrink(true),
				s.Font(theme.FontMono), s.FontFeatures("tnum"), s.FontSize(p.FontCaption),
				s.TextColor(func() s.Color {
					p := palette()
					if selected() && (endpoint() != "" || active()) {
						return p.Accent
					}
					return p.TextSecondary
				}), s.SingleLine(true))
			ui.Text(historyDate(c.Date, now)).Tooltip(c.Date.Format(time.RFC3339)).
				Style(s.Width(func() s.Length { return s.Px(dateWidth()) }), s.NoShrink(true), s.TextAlign(s.End), s.FontFeatures("tnum"),
					s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		selectionRail(0, func() s.Color {
			p := palette()
			if badge := endpoint(); badge != "" {
				if badge == "B" {
					return p.CompareBadgeB
				}
				return p.Accent
			}
			if selected() && active() {
				return p.Accent
			}
			return s.Transparent
		})
	})
}

func paintCommitGraph(p *ui.Painter, r ui.Rect, row *model.CommitGraphRow, pitch float32, bg s.Color, colors [8]s.Color) {
	x := func(lane int) float32 { return r.X + 10 + float32(lane)*pitch }
	top, mid, bottom := r.Y, r.Y+r.H/2, r.Y+r.H
	p.Clip(r, 0, func() {
		// The straight rails stay behind all curves, and nodes cover their junctions.
		edges := []struct {
			items  []model.GraphEdge
			y0, y1 float32
		}{{row.Passing, top, bottom}, {row.Incoming, top, mid}, {row.Outgoing, mid, bottom}}
		var curves [8]ui.Path
		var drawn [8]bool
		for _, group := range edges {
			for _, edge := range group.items {
				x0, x1 := x(edge.FromLane), x(edge.ToLane)
				color := edge.Color % len(colors)
				if x0 == x1 {
					p.Line(x0, group.y0-0.5, x0, group.y1+0.5, 1.75, colors[color])
					continue
				}
				bend := (group.y0 + group.y1) / 2
				curves[color].Cap(ui.RoundCap).MoveTo(x0, group.y0).CubeTo(x0, bend, x1, bend, x1, group.y1)
				drawn[color] = true
			}
		}
		for i, ok := range drawn {
			if ok {
				p.StrokePath(&curves[i], 1.75, colors[i])
			}
		}
		if row.Lane < 0 {
			return
		}
		cx, color := x(row.Lane), colors[row.Color%len(colors)]
		if row.Disconnected {
			p.Line(cx+4, mid+4, cx+5.5, mid+5.5, 1.5, color.Alpha(.65))
			p.Line(cx+7, mid+7, cx+8.5, mid+8.5, 1.5, color.Alpha(.65))
		}
		circle := func(radius float32) ui.Rect {
			return ui.Rect{X: cx - radius, Y: mid - radius, W: 2 * radius, H: 2 * radius}
		}
		switch {
		case row.IsHead:
			p.Fill(circle(6.75), bg, 6.75)
			p.Border(circle(5.5), color, 1.5, 5.5)
			p.Fill(circle(2.75), color, 2.75)
		case row.IsMerge:
			p.Fill(circle(5.5), bg, 5.5)
			p.Border(circle(4), color, 1.75, 4)
		default:
			p.Fill(circle(5), bg, 5)
			p.Fill(circle(3.5), color, 3.5)
		}
	})
}

type refGlyphKind uint8

const (
	refNoGlyph refGlyphKind = iota
	refCurrent
	refDetached
	refBranch
	refRemote
	refTag
	refStash
	refFolder
)

type refPillAppearance struct {
	label          string
	glyph          refGlyphKind
	fg, bg, border s.Color
	weight         s.Weight
}

func refPillStyle(p theme.Palette, ref string, lane int, branches []model.BranchInfo) refPillAppearance {
	return refPillStyleWithRemotes(p, ref, lane, remoteBranchSet(branches))
}

func refPillStyleWithRemotes(p theme.Palette, ref string, lane int, remotes map[string]struct{}) refPillAppearance {
	color := p.GraphLaneColors[lane%len(p.GraphLaneColors)]
	switch {
	case ref == "HEAD":
		return refPillAppearance{ref, refDetached, color.ActiveText, color.ActiveBg, color.ActiveBorder, s.Semibold}
	case strings.HasPrefix(ref, "HEAD -> "):
		return refPillAppearance{strings.TrimPrefix(ref, "HEAD -> "), refCurrent, color.ActiveText, color.ActiveBg, color.ActiveBorder, s.Semibold}
	case strings.HasPrefix(ref, "tag: "):
		return refPillAppearance{strings.TrimPrefix(ref, "tag: "), refTag, p.TagBadge, p.TagBadgeBg, p.TagBadgeBorder, s.Medium}
	}
	glyph := refBranch
	if _, ok := remotes[ref]; ok || strings.HasPrefix(ref, "origin/") {
		glyph = refRemote
	}
	return refPillAppearance{ref, glyph, color.PillText, color.PillBg, color.PillBorder, s.Medium}
}

func isSymbolicRemoteHead(ref string) bool {
	return strings.HasSuffix(ref, "/HEAD") || strings.Contains(ref, "/HEAD -> ")
}

func commitRefPills(p theme.Palette, c model.CommitItem, branches []model.BranchInfo, wrap bool) {
	commitRefPillsWithRemotes(p, c, remoteBranchSet(branches), wrap)
}

func commitRefPillsWithRemotes(p theme.Palette, c model.CommitItem, remotes map[string]struct{}, wrap bool) {
	lane := 0
	if c.Graph != nil {
		lane = c.Graph.Color
	}
	const visible = 4
	var extra []string
	count := 0
	for _, ref := range c.Refs {
		if isSymbolicRemoteHead(ref) {
			continue
		}
		if count < visible {
			refPill(p, refPillStyleWithRemotes(p, ref, lane, remotes), ref, wrap)
			count++
		} else {
			extra = append(extra, ref)
		}
	}
	if len(extra) > 0 {
		refPill(p, refPillAppearance{fmt.Sprintf("+%d", len(extra)), refNoGlyph, p.TextMuted, p.BgControl, p.BorderStrong, s.Medium},
			strings.Join(extra, "\n"), wrap)
	}
}

func refPill(p theme.Palette, a refPillAppearance, tip string, wrap bool) {
	row := ui.Row().Style(s.Height(p.RefPillHeight), s.Padding(0, 5), s.Gap(4),
		s.Radius(4), s.Align(s.Center), s.Background(a.bg), s.BorderWidth(1), s.BorderColor(a.border), s.Overflow(s.Clip))
	richTip := tip != "" && tip != a.label
	if richTip {
		row.Tooltip(tip)
	}
	if wrap {
		row.Style(s.NoShrink(true))
	} else {
		row.Style(s.MaxWidth(360), s.MinWidth(44), s.Shrink(1))
	}
	row.Children(func() {
		refGlyph(p, a.glyph, a.fg)
		lbl := ui.Text(a.label).Style(s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
			s.FontWeight(a.weight), s.TextColor(a.fg), s.SingleLine(true), s.Ellipsis("…"))
		if !richTip {
			lbl.TooltipTruncated()
		}
	})
}

func refGlyph(p theme.Palette, kind refGlyphKind, color s.Color) {
	switch kind {
	case refNoGlyph:
		return
	case refCurrent:
		vecCheck(color)
	case refDetached:
		vecAllCommits(color)
	case refFolder:
		vecRepoFolder(color)
	default:
		ui.Box().Style(s.Width(11), s.Height(10), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
			x, y := r.X, r.Y
			var path ui.Path
			path.Cap(ui.RoundCap)
			switch kind {
			case refBranch:
				path.MoveTo(x+3, y+2).LineTo(x+3, y+8).MoveTo(x+3, y+6).
					CubeTo(x+3, y+4, x+8, y+5, x+8, y+2)
				for _, dot := range []ui.Point{{X: x + 3, Y: y + 2}, {X: x + 3, Y: y + 8}, {X: x + 8, Y: y + 2}} {
					p.Fill(ui.Rect{X: dot.X - 1, Y: dot.Y - 1, W: 2, H: 2}, color, 1)
				}
			case refRemote:
				path.MoveTo(x+3, y+8).LineTo(x+8.5, y+8).
					CubeTo(x+11, y+8, x+11, y+4, x+8.5, y+4).
					CubeTo(x+8, y+0.5, x+3, y+0.5, x+3, y+4).
					CubeTo(x, y+4, x, y+8, x+3, y+8)
			case refTag:
				path.MoveTo(x+1.5, y+1.5).LineTo(x+6, y+1.5).LineTo(x+10, y+5.5).
					LineTo(x+6, y+9).LineTo(x+1.5, y+4.5).Close()
				p.Fill(ui.Rect{X: x + 3.25, Y: y + 2.75, W: 1.5, H: 1.5}, color, .75)
			case refStash:
				path.MoveTo(x+.75, y+4).LineTo(x+2.5, y+1.25).LineTo(x+8.5, y+1.25).
					LineTo(x+10.25, y+4).LineTo(x+10.25, y+8.75).LineTo(x+.75, y+8.75).Close()
				path.MoveTo(x+.75, y+4).LineTo(x+3.5, y+4).LineTo(x+4.5, y+5.75).
					LineTo(x+6.5, y+5.75).LineTo(x+7.5, y+4).LineTo(x+10.25, y+4)
			}
			p.StrokePath(&path, 1.25, color)
		})
	}
}

func historyDate(date, now time.Time) string {
	if date.IsZero() {
		return ""
	}
	date, now = date.Local(), now.Local()
	switch localDay := date.Format(time.DateOnly); localDay {
	case now.Format(time.DateOnly):
		return date.Format("Today at 15:04")
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return date.Format("Yesterday at 15:04")
	default:
		return fullHistoryDate(date)
	}
}

func fullHistoryDate(date time.Time) string {
	if date.IsZero() {
		return ""
	}
	return date.Local().Format("Jan 2, 2006 at 15:04")
}

func shortHash(hash string, n int) string {
	return hash[:min(n, len(hash))]
}

func commitShortHash(c model.CommitItem) string {
	if c.Hash != "" {
		return shortHash(c.Hash, 7)
	}
	return shortHash(c.ShortHash, 7)
}

func selectedCommit(vm *ViewModel) *model.CommitItem {
	if vm.SelectedCommitDetail != nil {
		return vm.SelectedCommitDetail
	}
	i := slices.IndexFunc(vm.Commits, func(c model.CommitItem) bool { return c.Hash == vm.SelectedCommitHash })
	if i >= 0 {
		return &vm.Commits[i]
	}
	return nil
}

func copyCommit(hash string, act Actions) func() {
	context := ui.Current()
	return func() {
		context.WriteClipboard(hash)
		if act.ShowCommitCopied != nil {
			act.ShowCommitCopied(shortHash(hash, 7))
		}
	}
}

func copyValue(text, label string, act Actions) func() {
	ctx := ui.Current()
	return func() {
		ctx.WriteClipboard(text)
		if act.ShowCopied != nil {
			act.ShowCopied(label)
		}
	}
}

func commitInspector(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, diffView func()) {
	ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgCanvas }), s.Overflow(s.Clip))...).Children(func() {
		type inspectorHeaderKey struct {
			palette  theme.Palette
			tab      CommitInspectorTab
			hash     string
			gitGUI   string
			editor   string
			external bool
		}
		ui.DynamicOn(func() inspectorHeaderKey {
			vm := read()
			apps := vm.externalApps()
			return inspectorHeaderKey{
				palette:  palette(),
				tab:      vm.InspectorTab,
				hash:     vm.SelectedCommitHash,
				gitGUI:   apps.GitGUI,
				editor:   apps.Editor,
				external: act.OpenExternal != nil,
			}
		}, func(key inspectorHeaderKey) {
			p := key.palette
			ui.Row().Style(s.Width(s.Fill), s.Height(p.InspectorBarHeight), s.NoShrink(true), s.Padding(0, 10),
				s.Gap(6), s.Align(s.Center), s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
				Children(func() {
					inspectorTab(p, "Commit", TabInspectorCommit, key.tab, act.SetCommitInspectorTab)
					inspectorTab(p, "Changes", TabInspectorChanges, key.tab, act.SetCommitInspectorTab)
					ui.Spacer()
					if key.hash == "" {
						return
					}
					vm := ui.Untrack(read)
					ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
						MiniAction(p, "Copy SHA", "Copy full commit SHA", false, copyCommit(key.hash, act)).Style(s.Height(max(20, p.SearchHeight-4)))
						if key.external {
							MiniAction(p, vm.gitGUILabel(), "Open repository in "+vm.gitGUILabel(), false, func() { act.OpenExternal(workspace.ToolGitGUI) }).Disabled(key.gitGUI == "").Style(s.Height(max(20, p.SearchHeight-4)))
							MiniAction(p, vm.editorLabel(), "Open repository in "+vm.editorLabel(), false, func() { act.OpenExternal(workspace.ToolEditor) }).Disabled(key.editor == "").Style(s.Height(max(20, p.SearchHeight-4)))
						}
					})
				})
		})
		ui.DynamicOn(func() string { return read().SelectedCommitHash }, func(hash string) {
			if hash == "" {
				ui.DynamicOn(palette, func(p theme.Palette) {
					EmptyState(p, "Select a commit", "Choose a commit to inspect its message and changed files.")
				})
				return
			}
			folders := newCollapsedFolders()
			ui.DynamicOn(func() CommitInspectorTab { return read().InspectorTab }, func(tab CommitInspectorTab) {
				if tab == TabInspectorCommit {
					ui.ScrollView().Style(paneStyle...).Children(func() {
						type detailKey struct {
							palette     theme.Palette
							hash        string
							subject     string
							body        string
							author      string
							email       string
							refsLen     int
							parentsLen  int
							branchesLen int
							commitsLen  int
						}
						ui.DynamicOn(func() detailKey {
							vm := read()
							c := selectedCommit(vm)
							if c == nil {
								return detailKey{palette: palette()}
							}
							return detailKey{
								palette:     palette(),
								hash:        c.Hash,
								subject:     c.Subject,
								body:        c.Body,
								author:      c.Author,
								email:       c.Email,
								refsLen:     len(c.Refs),
								parentsLen:  len(c.Parents),
								branchesLen: len(vm.Branches),
								commitsLen:  len(vm.Commits),
							}
						}, func(key detailKey) {
							if key.hash == "" {
								return
							}
							vm := ui.Untrack(read)
							if c := selectedCommit(vm); c != nil {
								commitDetailCard(key.palette, *c, vm, act)
							}
						})
					})
					return
				}
				type summaryKey struct {
					palette   theme.Palette
					hash      string
					subject   string
					body      string
					fileCount int
				}
				ui.DynamicOn(func() summaryKey {
					vm := read()
					c := selectedCommit(vm)
					if c == nil {
						return summaryKey{palette: palette()}
					}
					return summaryKey{
						palette:   palette(),
						hash:      c.Hash,
						subject:   c.Subject,
						body:      c.Body,
						fileCount: len(vm.CommitFiles),
					}
				}, func(key summaryKey) {
					if key.hash == "" {
						return
					}
					vm := ui.Untrack(read)
					if c := selectedCommit(vm); c != nil {
						commitSummary(key.palette, *c, vm.CommitFiles, act)
					}
				})
				ui.Split(splits.CommitFilesWidth, func() {
					ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...).Children(func() {
						fileActions := act
						fileActions.SelectFile = func(path string, _ bool) {
							if act.SelectCommitFile != nil {
								act.SelectCommitFile(path)
							}
						}
						fileTree(read, palette, fileActions, folders, func(vm *ViewModel) []model.FileChange { return vm.CommitFiles },
							ungroupedFiles, func(p theme.Palette, vm *ViewModel) {
								if vm.CommitFilesLoading {
									ui.Text("Loading commit files…").Style(s.Padding(8), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
								} else {
									EmptyState(p, "No changed files", "")
								}
							})
					})
				}, diffView).Limits(ui.SplitLimits{
					FirstMin: theme.HistoryFilesMinWidth, FirstMax: theme.HistoryFilesMaxWidth, SecondMin: theme.HistoryDiffMinWidth,
				}).Reset(theme.HistoryFilesDefaultWidth).Style(paneStyle...)
			})
		})
	})
}

func inspectorTab(p theme.Palette, label string, tab, active CommitInspectorTab, selectTab func(CommitInspectorTab)) {
	bg, fg, border, weight := s.Transparent, p.TextSecondary, s.Transparent, s.Medium
	hover := p.BgHover
	if tab == active {
		bg, fg, border, weight = p.BgElevated, p.TextPrimary, p.BorderStrong, s.Semibold
		if p.Dark {
			bg = p.BgControl
		}
		hover = bg
	}
	ui.ButtonBase().AccessSelected(tab == active).OnClick(func() {
		if selectTab != nil {
			selectTab(tab)
		}
	}).Style(s.Height(max(22, p.SearchHeight-2)), s.Padding(0, 10), s.Align(s.Center), s.Radius(5), s.Cursor(s.CursorPointer),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Hover(s.Background(hover))).
		Children(func() { ui.Text(label).Style(s.FontSize(p.FontBodySm), s.FontWeight(weight), s.TextColor(fg)) })
}

func stashPreview(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, diffView func()) {
	ui.Column().Style(paneStyle...).Children(func() {
		type stashHeaderKey struct {
			palette theme.Palette
			ref     string
			branch  string
			message string
			blocked bool
		}
		ui.DynamicOn(func() stashHeaderKey {
			vm := read()
			if vm.SelectedStash == nil {
				return stashHeaderKey{palette: palette()}
			}
			return stashHeaderKey{
				palette: palette(),
				ref:     vm.SelectedStash.Ref,
				branch:  stashBranch(*vm.SelectedStash),
				message: vm.SelectedStash.Message,
				blocked: actionsBlocked(vm),
			}
		}, func(key stashHeaderKey) {
			if key.ref == "" {
				return
			}
			vm := ui.Untrack(read)
			if vm.SelectedStash == nil {
				return
			}
			p, item, blocked := key.palette, *vm.SelectedStash, key.blocked
			stageHeader(palette, 8).Children(func() {
				Badge(p, item.Ref, p.Accent, p.AccentSubtle)
				ui.Text("·").Style(s.TextColor(p.TextMuted))
				ui.Text(key.branch).TooltipTruncated().Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
					s.MaxWidth(130), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Text("·").Style(s.TextColor(p.TextMuted))
				ui.Text(item.Message).TooltipTruncated().Style(s.Grow(1), s.MinWidth(60), s.FontSize(p.FontBodySm),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				ui.Row().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(func() {
					ActionButton(p, "Apply", BtnSecondary, blocked || act.ApplyStash == nil, func() { act.ApplyStash(item) }).
						Tooltip("Apply stash and keep it in Stashes")
					ActionButton(p, "Apply & Delete", BtnSecondary, blocked || act.PopStash == nil, func() { act.PopStash(item) }).
						Tooltip("Apply stash and delete it if clean (git stash pop)")
					ActionButton(p, "Drop", BtnDanger, blocked || act.OpenActionDialog == nil, func() {
						act.OpenActionDialog(ActionDialog{Kind: ActionDropStash, Stash: item})
					}).Tooltip("Permanently delete this stash")
					MiniAction(p, "", "Close stash preview", false, act.CloseStash, vecClose)
				})
			})
		})
		ui.Split(splits.ChangesWidth, func() {
			ui.Column().Style(paneStyle...).Children(func() {
				fileActions := act
				fileActions.SelectFile = func(path string, _ bool) {
					if act.SelectCommitFile != nil {
						act.SelectCommitFile(path)
					}
				}
				fileTree(read, palette, fileActions, newCollapsedFolders(), func(vm *ViewModel) []model.FileChange { return vm.StashFiles },
					ungroupedFiles, func(p theme.Palette, vm *ViewModel) {
						if vm.StashFilesLoading {
							EmptyState(p, "Loading stash files…", "")
						} else {
							EmptyState(p, "No changed files", "")
						}
					})
			})
		}, diffView).Limits(ui.SplitLimits{FirstMin: theme.ChangesMinWidth, FirstMax: theme.ChangesMaxWidth,
			SecondMin: theme.DiffMinWidth}).Reset(theme.ChangesDefaultWidth).Style(paneStyle...)
	})
}

func commitSummary(p theme.Palette, c model.CommitItem, files []model.FileChange, act Actions) {
	var additions, deletions int
	for _, f := range files {
		additions += f.Additions
		deletions += f.Deletions
	}
	tip := c.Subject
	if body := strings.TrimSpace(c.Body); body != "" {
		lines := strings.SplitN(body, "\n", 4)
		tip += "\n" + strings.Join(lines[:min(3, len(lines))], "\n")
		if len(lines) > 3 {
			tip += "…"
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(p.InspectorBarHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(8),
		s.Align(s.Center), s.Background(p.BgCanvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			ui.Text(c.Author).TooltipTruncated().Style(s.MaxWidth(140), s.NoShrink(true), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			hashPill(p, shortHash(c.Hash, 9), "Click to copy full SHA", p.TextMuted, s.Transparent, p.Accent, copyCommit(c.Hash, act))
			ui.Text(fullHistoryDate(c.Date)).Style(s.NoShrink(true), s.FontSize(p.FontCaption), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			subject := ui.Text(c.Subject).Style(s.Grow(1), s.MinWidth(60), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if tip != c.Subject {
				subject.Tooltip(tip)
			} else {
				subject.TooltipTruncated()
			}
			fileStats(p, additions, deletions, p.Added, p.Removed)
		})
}

func commitDetailCard(p theme.Palette, c model.CommitItem, vm *ViewModel, act Actions) {
	ui.Column().Selectable().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(14, 16), s.Gap(10)).Children(func() {
		if len(c.Refs) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(5)).
				Children(func() { commitRefPills(p, c, vm.Branches, true) })
		}
		ui.Text(c.Subject).Style(s.FontSize(p.FontBody+1), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
		if strings.TrimSpace(c.Body) != "" {
			ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(6), s.Background(p.BgInput),
				s.BorderWidth(1), s.BorderColor(p.BorderHairline)).
				Children(func() {
					ui.Text(c.Body).Style(s.Font(theme.FontMono), s.FontSize(p.FontMono), s.TextColor(p.TextSecondary))
				})
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			commitMetadataRow(p, "Author", func() {
				ui.Text(c.Author).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				if c.Email != "" {
					ui.Text("<"+c.Email+">").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
				}
			})
			commitMetadataRow(p, "Date", func() {
				date := fullHistoryDate(c.Date)
				if date != "" {
					date += " (" + c.Date.Local().Format("-07:00") + " · " + formatRelativeTime(c.Date) + ")"
				}
				ui.Text(date).Style(s.FontSize(p.FontBodySm), s.FontFeatures("tnum"), s.TextColor(p.TextPrimary))
			})
			commitMetadataRow(p, "Commit", func() {
				ui.Text(c.Hash).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"), s.TextColor(p.TextPrimary))
				MiniAction(p, "Copy", "Copy complete SHA", false, copyCommit(c.Hash, act))
			})
			if len(c.Parents) > 0 {
				commitMetadataRow(p, "Parents", func() {
					for _, parent := range c.Parents {
						if slices.ContainsFunc(vm.Commits, func(item model.CommitItem) bool { return item.Hash == parent }) && act.SelectCommit != nil {
							hashPill(p, shortHash(parent, 7), "Select parent "+parent, p.TextSecondary, p.BgControl, p.Accent,
								func() { act.SelectCommit(parent) })
						} else {
							Badge(p, shortHash(parent, 7), p.TextSecondary, p.BgControl).Tooltip(parent)
						}
					}
				})
			}
		})
	})
}

func commitMetadataRow(p theme.Palette, name string, children func()) {
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(name).Style(s.Width(54), s.NoShrink(true), s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
		children()
	})
}

func hashPill(p theme.Palette, label, tooltip string, fg, bg, hover s.Color, click func()) {
	ui.ButtonBase().Label(tooltip).Tooltip(tooltip).OnClick(click).Style(s.Height(max(18, p.FontCaption+5)), s.Padding(0, 3), s.Align(s.Center),
		s.NoShrink(true), s.Background(bg), s.Radius(4), s.Cursor(s.CursorPointer), s.TextColor(fg), s.Hover(s.TextColor(hover))).Children(func() {
		ui.Text(label).Style(s.Font(theme.FontMono), s.FontFeatures("tnum"), s.FontSize(p.FontCaption))
	})
}
