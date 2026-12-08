package views

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ChangesPane keeps folder state mounted across diff and repository refreshes.
func ChangesPane(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState) ui.Element {
	return ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgPane }), s.Overflow(s.Clip))...).Children(func() {
		ui.DynamicOn(func() string { return read().SelectedWorktreePath }, func(path string) {
			if path == "" {
				ui.Dynamic(func() {
					EmptyState(palette(), "No repository selected", "Select a repository or worktree to inspect changes.")
				})
				return
			}
			allFiles := func(vm *ViewModel) []model.FileChange { return vm.Changes }
			results := fileFilterBar(read, palette, act, allFiles)
			all := ui.NewMemoFunc(func() workingFiles {
				vm := read()
				return workingFileGroups(vm, vm.Changes)
			}, workingFiles.equal)
			shown := ui.NewMemoFunc(func() workingFiles {
				vm, files := read(), results()
				if len(files) == len(vm.Changes) {
					return all.Get()
				}
				return workingFileGroups(vm, files)
			}, workingFiles.equal)
			ui.SplitVerticalPercent(splits.ChangesUnstagedPct, func() {
				changesSection(read, palette, act, "Unstaged", "Stage",
					func() string { return ResolveShortcutsFor(read()).TooltipWithShortcut("Stage all unstaged changes", CmdStageAll) },
					act.StageAll,
					func() (int, int) {
						files := all.Get()
						return len(files.unstaged), len(files.conflicts)
					},
					func() []fileGroup {
						files := shown.Get()
						return []fileGroup{{title: "Conflicts", files: files.conflicts}, {files: files.unstaged, editable: true}}
					})
			}, func() {
				changesSection(read, palette, act, "Staged", "Unstage",
					func() string { return ResolveShortcutsFor(read()).TooltipWithShortcut("Unstage all staged changes", CmdUnstageAll) },
					act.UnstageAll,
					func() (int, int) { return len(all.Get().staged), 0 },
					func() []fileGroup { return []fileGroup{{files: shown.Get().staged, editable: true, staged: true}} })
			}).Limits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).Reset(theme.ChangesUnstagedDefaultPct).Style(paneStyle...)
		})
	})
}

func changesSection(read func() *ViewModel, palette func() theme.Palette, act Actions, title, label string, tooltip func() string, onClick func(), counts func() (int, int), groups func() []fileGroup) {
	ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...).Children(func() {
		header := ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(max(26, palette().SearchHeight+2)) }),
			s.NoShrink(true), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.Background(func() s.Color { return palette().BgControl }), s.BorderColor(func() s.Color { return palette().BorderHairline }),
		)
		if title == "Unstaged" {
			header.ContextMenu(func(m *ui.Menu) {
				n, _ := counts()
				blocked := n == 0 || actionsBlocked(read())
				m.Item("Stage All").Disabled(blocked || onClick == nil).OnClick(onClick)
				m.Item("Discard All Unstaged…").Danger().Disabled(blocked || act.RequestDiscardFolder == nil).
					OnClick(func() { act.RequestDiscardFolder("") })
			})
		}
		header.Children(func() {
			ui.Dynamic(func() {
				p := palette()
				ui.Text(title).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
				if n, _ := counts(); n > 0 {
					Badge(p, fmt.Sprint(n), p.TextSecondary, p.BgPane)
				}
			})
			ui.Spacer()
			actionButton(palette, label, func() ButtonVariant { return BtnSecondary }, func() bool {
				n, _ := counts()
				return n == 0 || actionsBlocked(read()) || onClick == nil
			}, onClick).Tooltip(tooltip)
		})
		fileTreeList(read, palette, act, newCollapsedFolders(), func() bool {
			return slices.ContainsFunc(groups(), func(group fileGroup) bool { return len(group.files) != 0 })
		}, func(*ViewModel) []fileGroup { return groups() }, func() {
			n, conflicts := counts()
			label := "No matching files"
			if n+conflicts == 0 {
				label = "No " + strings.ToLower(title) + " changes"
			}
			p := palette()
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(label).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.TextAlign(s.Center))
			})
		})
	})
}

func ungroupedFiles(_ *ViewModel, files []model.FileChange) []fileGroup {
	return []fileGroup{{files: files}}
}

type workingFiles struct {
	conflicts, unstaged, staged []model.FileChange
}

func (f workingFiles) equal(other workingFiles) bool {
	return slices.Equal(f.conflicts, other.conflicts) && slices.Equal(f.unstaged, other.unstaged) && slices.Equal(f.staged, other.staged)
}

func workingFileGroups(vm *ViewModel, files []model.FileChange) workingFiles {
	var groups workingFiles
	for _, f := range files {
		switch {
		case vm.IsConflicted(f):
			f.Status = "U"
			groups.conflicts = append(groups.conflicts, f)
		case f.Staged:
			groups.staged = append(groups.staged, f)
		default:
			groups.unstaged = append(groups.unstaged, f)
		}
	}
	return groups
}

func (vm *ViewModel) IsConflicted(f model.FileChange) bool {
	return slices.Contains(vm.OperationState.ConflictFiles, f.Path) || strings.Contains(f.Status, "U") || f.Status == "AA" || f.Status == "DD"
}

func hasStagedChanges(vm *ViewModel) bool {
	return slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Staged && !vm.IsConflicted(f) })
}

func (vm *ViewModel) CanCommit() bool {
	return localChangesOpen(vm) && !vm.Committing && strings.TrimSpace(vm.CommitSubject) != "" && (vm.Amend || hasStagedChanges(vm))
}

func commitDock(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) {
	subject, subjectChanged := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.CommitSubject, vm.InputEdits.CommitSubject}
	}, func(value string, _ ...uint64) {
		if act.SetCommitSubject != nil {
			act.SetCommitSubject(value)
		}
	})
	description, descriptionChanged := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.CommitDescription, vm.InputEdits.CommitDescription}
	}, func(value string, _ ...uint64) {
		if act.SetCommitDescription != nil {
			act.SetCommitDescription(value)
		}
	})
	amend := ui.NewSignal(ui.Untrack(read).Amend)
	ui.Watch(func() bool { return read().Amend }, func(value, _ bool) { amend.Set(value) })

	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.NoShrink(true),
		s.Background(func() s.Color { return palette().BgPane }),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusMd), s.BorderWidth(1), s.Overflow(s.Clip),
			s.BorderColor(func() s.Color { return palette().BorderStrong }), s.Background(func() s.Color { return palette().BgInput }),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.TextInput(subject).Placeholder("Commit subject").Label("Commit subject").
					FocusBind(splits.focusTarget, searchFocus{focusCommit, visible}).
					OnChange(subjectChanged).Style(
					s.BorderWidth(0), s.Background(s.Transparent), s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.Padding(6, 8),
					s.FontSize(func() float32 { return palette().FontBodySm }),
				)
				ui.Dynamic(func() {
					n := utf8.RuneCountInString(subject.Get())
					if n == 0 {
						return
					}
					p := palette()
					fg := p.TextMuted
					if n > 50 {
						fg = p.Modified
					}
					ui.Text(fmt.Sprint(n)).Style(s.Padding(0, 8, 0, 4), s.NoShrink(true), s.Font(theme.FontMono),
						s.FontSize(p.FontCaption), s.FontFeatures("tnum"), s.TextColor(fg))
				})
			})
			ui.Dynamic(func() { HairlineH(palette()) })
			ui.TextArea(description).Lines(2, 4).Placeholder("Description").Label("Commit description").OnChange(descriptionChanged).Style(
				s.BorderWidth(0), s.Background(s.Transparent), s.Width(s.Fill), s.Padding(6, 8),
				s.FontSize(func() float32 { return palette().FontBodySm }),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Checkbox(amend, "Amend").
				OnChange(func() {
					if act.SetAmend != nil {
						act.SetAmend(amend.Get())
					}
				}).
				Style(s.FontSize(func() float32 { return palette().FontCaption }), s.TextColor(func() s.Color { return palette().TextSecondary }))
			ui.Spacer()
			ui.DynamicOn(func() string {
				vm := read()
				if vm.Committing {
					return "Committing…"
				}
				if vm.Amend {
					return "Amend"
				}
				return "Commit"
			}, func(label string) {
				actionButton(palette, label, func() ButtonVariant { return BtnPrimary },
					func() bool { return !read().CanCommit() }, act.Commit).
					Tooltip(func() string { return ResolveShortcutsFor(read()).TooltipWithShortcut("Commit", CmdCommit) })
			})
		})
	})
}
