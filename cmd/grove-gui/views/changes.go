package views

import (
	"fmt"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ChangesPane keeps folder state mounted across diff and repository refreshes.
func ChangesPane(read func() *ViewModel, palette func() theme.Palette, act Actions) ui.Element {
	return ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgPane }), s.Overflow(s.Clip))...).Children(func() {
		ui.DynamicOn(func() string { return read().SelectedWorktreePath }, func(path string) {
			if path == "" {
				ui.Dynamic(func() {
					EmptyState(palette(), "No repository selected", "Select a repository or worktree to inspect changes.")
				})
				return
			}
			folders := newCollapsedFolders()
			fileTree(read, palette, act, folders, func(vm *ViewModel) []model.FileChange { return vm.Changes },
				workingFileGroups, func(p theme.Palette, _ *ViewModel) {
					EmptyState(p, "Working tree clean", "No staged or unstaged changes.")
				})
			ui.Dynamic(func() { HairlineH(palette()) })
			commitDock(read, palette, act)
		})
	})
}

func ungroupedFiles(_ *ViewModel, files []model.FileChange) []fileGroup {
	return []fileGroup{{files: files}}
}

func workingFileGroups(vm *ViewModel, files []model.FileChange) []fileGroup {
	conflicts := fileGroup{title: "Conflicts"}
	staged := fileGroup{title: "Staged", editable: true}
	unstaged := fileGroup{title: "Unstaged", editable: true}
	for _, f := range files {
		if isConflicted(vm, f) {
			f.Status = "U"
			conflicts.files = append(conflicts.files, f)
		} else if f.Staged {
			staged.files = append(staged.files, f)
		} else {
			unstaged.files = append(unstaged.files, f)
		}
	}
	return []fileGroup{conflicts, staged, unstaged}
}

func isConflicted(vm *ViewModel, f model.FileChange) bool {
	return slices.Contains(vm.OperationState.ConflictFiles, f.Path) || strings.Contains(f.Status, "U") || f.Status == "AA" || f.Status == "DD"
}

func hasStagedChanges(vm *ViewModel) bool {
	return slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Staged && !isConflicted(vm, f) })
}

func commitDock(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	vm := ui.Untrack(read)
	msgSig := ui.NewSignal(vm.CommitMessage)
	amendSig := ui.NewSignal(vm.Amend)
	ui.Watch(func() string { return read().CommitMessage }, func(msg, _ string) { msgSig.Set(msg) })
	ui.Watch(func() bool { return read().Amend }, func(amend, _ bool) { amendSig.Set(amend) })

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(8),
		s.Gap(6),
		s.Background(func() s.Color { return palette().BgPane }),
		s.NoShrink(true),
	).Children(func() {
		ui.TextArea(msgSig).
			Lines(2, 4).
			Placeholder("Commit message… (⌘↩)").
			OnChange(func() {
				if act.SetCommitMessage != nil {
					act.SetCommitMessage(msgSig.Get())
				}
			}).Label("Commit message").Style(
			s.Width(s.Fill),
			s.FontSize(func() float32 { return palette().FontBodySm }),
			s.Background(func() s.Color { return palette().BgInput }),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Radius(theme.RadiusMd),
			s.Padding(6, 8),
		)

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Checkbox(amendSig, "Amend").
				OnChange(func() {
					if act.SetAmend != nil {
						act.SetAmend(amendSig.Get())
					}
				}).
				Style(s.FontSize(func() float32 { return palette().FontCaption }), s.TextColor(func() s.Color { return palette().TextSecondary }))
			ui.Spacer()
			ui.Dynamic(func() {
				vm := read()
				label := "Commit"
				if vm.Committing {
					label = "Committing…"
				}
				canCommit := !vm.Committing && (hasStagedChanges(vm) || vm.Amend) && strings.TrimSpace(msgSig.Get()) != ""
				ActionButton(palette(), label, BtnPrimary, !canCommit, act.Commit).Tooltip("Commit (⌘↩)")
			})
		})

		ui.Dynamic(func() {
			p, vm := palette(), read()
			label := "Push"
			if vm.Pushing {
				label = "Pushing…"
			} else if vm.SelectedRepo != nil && vm.SelectedRepo.Ahead > 0 {
				label = fmt.Sprintf("Push ↑%d", vm.SelectedRepo.Ahead)
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ActionButton(p, label, BtnSecondary, vm.Pushing, act.Push).Tooltip("Push (⌘P)").Style(s.Grow(1), s.MinWidth(0))
				ActionButton(p, "MR ↗", BtnSecondary, false, act.OpenMR).Tooltip("Create MR / PR (⇧⌘M)")
			})
		})
	})
}
