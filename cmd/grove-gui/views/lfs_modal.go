package views

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func lfsModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	size := ui.Current().Size()
	open, tab := ui.NewSignal(true), ui.NewSignal(0)
	pattern, filter := ui.NewSignal(""), ui.NewSignal("")
	pointersOnly := ui.NewSignal(false)
	closeDialog := func() { open.Set(false) }
	ui.Watch(open.Get, func(active, _ bool) {
		if !active {
			safeCall(act.CloseLFSModal)
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Style(s.Width(580), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(540, max(340, size.Get().Height-48))) }),
			s.Background(func() s.Color { return palette().BgElevated }), s.Radius(theme.RadiusModal), s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }), s.Overflow(s.Clip), modalPanelTransition())
		ui.Column().Style(s.Width(s.Fill), s.Height(func() s.Length {
			return s.Px(min(540, max(340, size.Get().Height-48)))
		}), s.MaxHeight(s.Fill), s.MinHeight(0)).Children(func() {
			type lfsHeaderKey struct {
				palette   theme.Palette
				repoName  string
				blocked   bool
				installed bool
				enabled   bool
			}
			ui.DynamicOn(func() lfsHeaderKey {
				vm := read()
				repoName := ""
				if vm.SelectedRepo != nil {
					repoName = vm.SelectedRepo.Name
				}
				return lfsHeaderKey{
					palette:   palette(),
					repoName:  repoName,
					blocked:   actionsBlocked(vm) || vm.LFSBusy,
					installed: vm.LFSStatus.Installed,
					enabled:   vm.LFSStatus.Enabled,
				}
			}, func(key lfsHeaderKey) {
				lfsHeader(key.palette, key.repoName, key.blocked || !key.installed || !key.enabled, act, closeDialog)
			})
			type lfsNoticeKey struct {
				palette   theme.Palette
				loading   bool
				enabled   bool
				installed bool
				blocked   bool
			}
			ui.DynamicOn(func() lfsNoticeKey {
				vm := read()
				return lfsNoticeKey{
					palette:   palette(),
					loading:   vm.LFSStatusLoading,
					enabled:   vm.LFSStatus.Enabled,
					installed: vm.LFSStatus.Installed,
					blocked:   actionsBlocked(vm) || vm.LFSBusy,
				}
			}, func(key lfsNoticeKey) {
				lfsInstallNotice(key.palette, key.loading, key.enabled, key.installed, key.blocked, act)
			})
			type lfsTabBarKey struct {
				palette      theme.Palette
				tab          int
				busy         bool
				busyMsg      string
				filesCount   int
				pointerCount int
			}
			ui.DynamicOn(func() lfsTabBarKey {
				vm := read()
				return lfsTabBarKey{
					palette:      palette(),
					tab:          tab.Get(),
					busy:         vm.LFSBusy,
					busyMsg:      vm.LFSBusyMessage,
					filesCount:   len(vm.LFSFiles),
					pointerCount: vm.LFSStatus.PointerCount,
				}
			}, func(key lfsTabBarKey) {
				p := key.palette
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
					SegmentedControl(p, []string{"Tracked & Files", "Locks"}, key.tab, false, func(next int) {
						tab.Set(next)
						if next == 1 {
							safeCall(act.LFSLoadLocks)
						}
					})
					ui.Spacer()
					if key.busy {
						ui.Spinner().Style(s.FontSize(p.FontCaption), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(key.busyMsg).Style(s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
					} else {
						telemetryNum(p, fmt.Sprintf("%d files · %d pointers", key.filesCount, key.pointerCount), p.TextMuted)
					}
				})
			})
			type lfsOutputKey struct {
				palette theme.Palette
				output  string
			}
			ui.DynamicOn(func() lfsOutputKey {
				return lfsOutputKey{palette(), read().LFSOutput}
			}, func(key lfsOutputKey) {
				if key.output != "" {
					p := key.palette
					ui.Text(key.output).Tooltip(key.output).Style(s.Width(s.Fill), s.Padding(4, 16), s.NoShrink(true),
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			ui.DynamicOn(tab.Get, func(active int) {
				if active == 1 {
					lfsLocksTab(read, palette, act)
				} else {
					lfsFilesTab(read, palette, act, pattern, filter, pointersOnly)
				}
			})
		})
	})
}

func lfsHeader(p theme.Palette, repoName string, blocked bool, act Actions, closeDialog func()) {
	title := "Git LFS"
	if repoName != "" {
		title += " — " + repoName
	}
	compact := p
	compact.FontBodySm = min(p.FontBodySm, 13)
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
		ui.Text(title).Tooltip(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontModalTitle), s.FontWeight(s.Semibold),
			s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
		ActionButton(compact, "Prune", BtnSecondary, blocked || act.LFSPrune == nil, act.LFSPrune).
			Tooltip("Remove stale unreferenced LFS objects (git lfs prune)")
		ActionButton(compact, "Fetch", BtnSecondary, blocked || act.LFSFetch == nil, act.LFSFetch).
			Tooltip("Download LFS objects without modifying working files (git lfs fetch)")
		ActionButton(compact, "LFS Pull", BtnPrimary, blocked || act.LFSPull == nil, act.LFSPull).
			Tooltip("Fetch and checkout LFS files (git lfs pull)")
		MiniAction(p, "", "Close Git LFS", false, closeDialog, vecClose)
	})
}

func lfsInstallNotice(p theme.Palette, loading, enabled, installed, blocked bool, act Actions) {
	switch {
	case loading || enabled:
		return
	case !installed:
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 16, 0, 16), s.NoShrink(true)).Children(func() {
			actionCallout(p, "git-lfs is not installed on PATH. Install with 'brew install git-lfs' to use Git LFS.",
				p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)
		})
	default:
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true), s.Background(p.BgPane),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
			ui.Text("Git LFS is not initialized in this repository.").
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
			ActionButton(p, "Install LFS", BtnPrimary, blocked || act.LFSInstall == nil, act.LFSInstall)
		})
	}
}

func lfsFilesTab(read func() *ViewModel, palette func() theme.Palette, act Actions, pattern, filter *ui.Signal[string], pointersOnly *ui.Signal[bool]) {
	lfsPatterns(read, palette, act, pattern)
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 16, 4, 16), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.SearchField(filter).Placeholder("Filter LFS files…").Label("Filter LFS files").
			Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }),
				s.Padding(0, 24, 0, 26), s.FontSize(func() float32 { return palette().FontCaption }),
				s.Radius(6), s.Background(func() s.Color { return palette().BgInput }))
		ui.Dynamic(func() {
			if n := read().LFSStatus.PointerCount; n > 0 {
				FilterChip(palette(), "Pointers only", pointersOnly.Get(), n, func() { pointersOnly.Set(!pointersOnly.Get()) })
			}
		})
	})
	files := ui.NewMemoFunc(func() []model.LFSFile {
		all := read().LFSFiles
		query, only := strings.ToLower(strings.TrimSpace(filter.Get())), pointersOnly.Get()
		if query == "" && !only {
			return all
		}
		var results []model.LFSFile
		for _, file := range all {
			if (!only || !file.Downloaded) && strings.Contains(strings.ToLower(file.Path), query) {
				results = append(results, file)
			}
		}
		return results
	}, slices.Equal)
	ui.DynamicOn(func() bool {
		vm := read()
		return !vm.LFSFilesLoading && vm.LFSFilesError == "" && len(files.Get()) > 0
	}, func(show bool) {
		if !show {
			ui.Dynamic(func() {
				vm, p := read(), palette()
				switch {
				case vm.LFSFilesLoading:
					lfsLoading(p, "Listing LFS files…")
				case vm.LFSFilesError != "":
					ui.Box().Style(s.Width(s.Fill), s.Padding(8, 16)).Children(func() { errorBanner(p, vm.LFSFilesError) })
				case len(vm.LFSFiles) > 0:
					EmptyState(p, "No matching LFS files", "")
				default:
					EmptyState(p, "No LFS files tracked", "Track a file pattern above to store large assets with Git LFS.")
				}
			})
			return
		}
		list := ui.List(files.Get, func(f model.LFSFile) string { return f.Path }, func(f model.LFSFile, _ ui.ListRow) {
			type lfsFileRowKey struct {
				palette theme.Palette
				blocked bool
			}
			ui.DynamicOn(func() lfsFileRowKey {
				vm := read()
				return lfsFileRowKey{
					palette: palette(),
					blocked: actionsBlocked(vm) || vm.LFSBusy || !vm.LFSStatus.Installed,
				}
			}, func(key lfsFileRowKey) {
				lfsFileRow(key.palette, key.blocked, f, act)
			})
		}).RowHeight(ui.Untrack(palette).FileRowHeight).Overscan(10).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120))
		ui.Watch(func() float32 { return palette().FileRowHeight }, func(h, _ float32) { list.RowHeight(h) })
	})
}

func lfsPatterns(read func() *ViewModel, palette func() theme.Palette, act Actions, pattern *ui.Signal[string]) {
	canTrack := func() bool {
		vm := read()
		return !actionsBlocked(vm) && !vm.LFSBusy && vm.LFSStatus.Installed && act.LFSTrack != nil && strings.TrimSpace(pattern.Get()) != ""
	}
	track := func() {
		if canTrack() {
			act.LFSTrack(strings.TrimSpace(pattern.Get()))
			pattern.Set("")
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16), s.Gap(6), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
		ui.Text("TRACKED PATTERNS").Style(s.FontSize(func() float32 { return palette().FontCaption }),
			s.FontWeight(s.Semibold), s.LetterSpacing(.6), s.TextColor(func() s.Color { return palette().TextMuted }))
		type patternsKey struct {
			palette  theme.Palette
			patterns string
			blocked  bool
		}
		ui.DynamicOn(func() patternsKey {
			vm := read()
			return patternsKey{
				palette:  palette(),
				patterns: strings.Join(vm.LFSStatus.TrackedPatterns, "\x00"),
				blocked:  actionsBlocked(vm) || vm.LFSBusy || !vm.LFSStatus.Installed || act.LFSUntrack == nil,
			}
		}, func(key patternsKey) {
			p := key.palette
			if key.patterns == "" {
				ui.Text("No patterns tracked in .gitattributes yet.").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
				return
			}
			trackedList := strings.Split(key.patterns, "\x00")
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(64)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
					side := max(16, p.FontCaption+4)
					for _, tracked := range trackedList {
						ui.Row().Style(s.Height(max(22, p.SearchHeight-2)), s.MaxWidth(s.Fill), s.Padding(0, 3, 0, 7), s.Gap(4),
							s.Radius(4), s.Background(p.BgControl), s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Align(s.Center)).
							Children(func() {
								ui.Text(tracked).Tooltip(tracked).Style(s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
									s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
								MiniAction(p, "", "Untrack "+tracked, true, func() { act.LFSUntrack(tracked) }, vecClose).
									Disabled(key.blocked).
									Style(s.Width(side), s.MinWidth(side), s.Height(side), s.Padding(0))
							})
					}
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.TextInput(pattern).Placeholder("*.ext (e.g. *.png, *.prefab, *.fbx)").OnSubmit(track).Label("LFS track pattern").
				Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }),
					s.Padding(0, 8), s.Background(func() s.Color { return palette().BgInput }), s.BorderWidth(1),
					s.BorderColor(func() s.Color { return palette().BorderStrong }), s.Radius(6), s.FontSize(func() float32 { return palette().FontBodySm }))
			ui.Dynamic(func() { ActionButton(palette(), "Track", BtnSecondary, !canTrack(), track) })
		})
	})
}

func lfsListRow(p theme.Palette) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 16), s.Gap(8),
		s.Align(s.Center), s.Hover(s.Background(p.BgHover)))
}

func lfsPath(p theme.Palette, path string) {
	dir, base := splitDirBase(path)
	ui.Row().Tooltip(path).Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center),
		s.Font(theme.FontMono), s.FontSize(p.FontCaption)).Children(func() {
		if dir != "" {
			ui.Text(dir).Style(s.MinWidth(0), s.Shrink(100), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(p.TextMuted))
		}
		ui.Text(base).Style(s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(p.TextPrimary))
	})
}

func lfsFileRow(p theme.Palette, blocked bool, f model.LFSFile, act Actions) {
	tip, color := "Pointer only — not downloaded", p.HealthWarn
	if f.Downloaded {
		tip, color = "Downloaded locally", p.HealthOK
	}
	sizeWidth := max(66, float32(math.Ceil(float64(p.FontCaption*5.2))))
	pullWidth := max(44, float32(math.Ceil(float64(p.FontCaption*3.4))))
	lfsListRow(p).Children(func() {
		vecCircle(f.Downloaded, color).Label(tip).Tooltip(tip)
		lfsPath(p, f.Path)
		ui.Text(FormatBytes(f.SizeBytes)).Style(s.Width(sizeWidth), s.TextAlign(s.End), s.NoShrink(true), s.Font(theme.FontMono),
			s.FontSize(p.FontCaption), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		ui.Row().Style(s.Width(pullWidth), s.NoShrink(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
			if !f.Downloaded {
				HunkActionPill(p, "Pull", false, func() { act.LFSPullFile(f.Path) }).Label("Pull "+f.Path).
					Disabled(blocked || act.LFSPullFile == nil).
					Style(s.Height(max(18, p.FileRowHeight-6)), s.Padding(0, 4), s.Background(p.AccentSubtle), s.TextColor(p.Accent))
			}
		})
	})
}

func lfsLocksTab(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	type locksHeaderKey struct {
		palette  theme.Palette
		count    int
		disabled bool
	}
	ui.DynamicOn(func() locksHeaderKey {
		vm := read()
		return locksHeaderKey{
			palette:  palette(),
			count:    len(vm.LFSLocks),
			disabled: !vm.LFSStatus.Enabled || vm.LFSLocksLoading || vm.LFSBusy || act.LFSRefreshLocks == nil,
		}
	}, func(key locksHeaderKey) {
		p := key.palette
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 16, 6, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
			count := "No active locks"
			if key.count > 0 {
				count = fmt.Sprintf("%d active locks", key.count)
			}
			ui.Text(count).Style(s.Grow(1), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
			ActionButton(p, "Refresh Locks", BtnSecondary, key.disabled, act.LFSRefreshLocks)
		})
	})
	ui.DynamicOn(func() bool {
		vm := read()
		return !vm.LFSLocksLoading && vm.LFSLocksError == "" && len(vm.LFSLocks) > 0
	}, func(show bool) {
		if !show {
			ui.Dynamic(func() {
				vm, p := read(), palette()
				switch {
				case vm.LFSLocksLoading:
					lfsLoading(p, "Fetching LFS locks…")
				case vm.LFSLocksError != "":
					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16), s.Gap(8)).Children(func() {
						errorBanner(p, vm.LFSLocksError)
						ActionButton(p, "Retry", BtnSecondary, vm.LFSBusy || act.LFSRefreshLocks == nil, act.LFSRefreshLocks)
					})
				default:
					EmptyState(p, "No active locks", "Lock binary assets from the file tree context menu to prevent merge conflicts.")
				}
			})
			return
		}
		height := func() float32 { return max(28, palette().FileRowHeight+4) }
		list := ui.List(func() []model.LFSLock { return read().LFSLocks }, func(lock model.LFSLock) string { return lock.ID },
			func(lock model.LFSLock, _ ui.ListRow) {
				type lfsLockRowKey struct {
					palette theme.Palette
					blocked bool
				}
				ui.DynamicOn(func() lfsLockRowKey {
					vm := read()
					return lfsLockRowKey{
						palette: palette(),
						blocked: actionsBlocked(vm) || vm.LFSBusy || act.LFSUnlock == nil,
					}
				}, func(key lfsLockRowKey) {
					lfsLockRow(key.palette, key.blocked, lock, act)
				})
			}).RowHeight(ui.Untrack(height)).Overscan(8).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120))
		ui.Watch(height, func(h, _ float32) { list.RowHeight(h) })
	})
}

func lfsLockRow(p theme.Palette, blocked bool, lock model.LFSLock, act Actions) {
	lfsListRow(p).Children(func() {
		ui.Box().Style(s.Width(10), s.Height(11), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
			painter.Fill(ui.Rect{X: r.X + 2, Y: r.Y, W: 6, H: 8}, p.HealthWarn, 3)
			painter.Fill(ui.Rect{X: r.X + 3, Y: r.Y + 1.5, W: 4, H: 5}, p.BgElevated, 2)
			painter.Fill(ui.Rect{X: r.X, Y: r.Y + 4, W: 10, H: 7}, p.HealthWarn, 2)
		})
		lfsPath(p, lock.Path)
		ui.Text(lock.Owner).Tooltip(lock.Owner).Style(s.MaxWidth(104), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"),
			s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
		telemetryNum(p, "#"+lock.ID, p.TextMuted)
		MiniAction(p, "Unlock", "Unlock "+lock.Path, true, func() { act.LFSUnlock(lock.Path, false) }).
			Disabled(blocked)
	})
}

func lfsLoading(p theme.Palette, label string) {
	ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
		ui.Spinner().Style(s.TextColor(p.Accent))
		ui.Text(label).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
	})
}
