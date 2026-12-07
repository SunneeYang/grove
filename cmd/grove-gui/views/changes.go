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
		type target struct {
			path string
			tab  MiddleTab
		}
		ui.DynamicOn(func() target {
			vm := read()
			return target{vm.SelectedWorktreePath, vm.MiddleTab}
		}, func(current target) {
			if current.path == "" {
				ui.Dynamic(func() {
					EmptyState(palette(), "No repository selected", "Select a repository or worktree to inspect changes.")
				})
				return
			}
			folders := newCollapsedFolders()
			if current.tab == TabBranch {
				ui.Dynamic(func() { branchComparison(palette(), *read()) })
				fileTree(read, palette, act, folders, func(vm *ViewModel) []model.FileChange { return vm.BranchChanges },
					ungroupedFiles, func(p theme.Palette, vm *ViewModel) {
						if vm.BranchBase != "" {
							EmptyState(p, "No branch delta", fmt.Sprintf("HEAD matches %s.", vm.BranchBase))
						}
					})
				return
			}
			fileTree(read, palette, act, folders, func(vm *ViewModel) []model.FileChange { return vm.Changes },
				workingFileGroups, func(p theme.Palette, _ *ViewModel) {
					EmptyState(p, "Working tree clean", "No staged or unstaged changes.")
				})
			ui.Dynamic(func() {
				p, vm := palette(), read()
				HairlineH(p)
				staged := 0
				for _, group := range workingFileGroups(vm, vm.Changes) {
					if group.title == "Staged" {
						staged = len(group.files)
					}
				}
				commitDock(p, *vm, staged, act)
			})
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
		if slices.Contains(vm.OperationState.ConflictFiles, f.Path) || strings.Contains(f.Status, "U") || f.Status == "AA" || f.Status == "DD" {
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

func commitDock(p theme.Palette, vm ViewModel, stagedCount int, act Actions) {
	msgSig := ui.NewSignal(vm.CommitMessage)
	amendSig := ui.NewSignal(vm.Amend)

	ahead := 0
	if vm.SelectedRepo != nil {
		ahead = vm.SelectedRepo.Ahead
	}
	pushLabel := "Push"
	if ahead > 0 {
		pushLabel = fmt.Sprintf("Push ↑%d", ahead)
	}
	if vm.Pushing {
		pushLabel = "Pushing…"
	}

	commitLabel := "Commit"
	if vm.Committing {
		commitLabel = "Committing…"
	}
	canCommit := !vm.Committing && (stagedCount > 0 || vm.Amend) && strings.TrimSpace(vm.CommitMessage) != ""

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(8),
		s.Gap(6),
		s.Background(p.BgPane),
		s.NoShrink(true),
	).Children(func() {
		ta := ui.TextArea(msgSig).
			Lines(2, 4).
			Placeholder("Commit message… (⌘⏎)").
			OnChange(func() {
				if act.SetCommitMessage != nil {
					act.SetCommitMessage(msgSig.Get())
				}
			}).
			OnSubmit(func() {
				if canCommit && act.Commit != nil {
					act.Commit()
				}
			})
		ta.Style(
			s.Width(s.Fill),
			s.FontSize(p.FontBodySm),
			s.Background(p.BgInput),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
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
				Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
			ui.Spacer()
			ActionButton(p, commitLabel, BtnPrimary, !canCommit, act.Commit)
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ActionButton(p, pushLabel, BtnSecondary, vm.Pushing, act.Push).Style(s.Grow(1), s.MinWidth(0))
			ActionButton(p, "MR ↗", BtnSecondary, false, act.OpenMR).Tooltip("Open Merge / Pull Request in browser")
		})
	})
}

func branchComparison(p theme.Palette, vm ViewModel) {
	base := vm.BranchBase
	if base == "" {
		base = "base"
	}
	var totalAdd, totalDel int
	for _, f := range vm.BranchChanges {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(8),
		s.Gap(4),
		s.Background(p.AccentSubtle.Alpha(0.6)),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Text("Comparing").Style(
				s.FontSize(p.FontCaption),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)
			Badge(p, base+"...HEAD", p.Accent, p.BgElevated, s.MaxWidth(160), s.Ellipsis("…"))
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(fmt.Sprintf("%d files", len(vm.BranchChanges))).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)
			if totalAdd > 0 {
				telemetryNum(p, fmt.Sprintf("+%d", totalAdd), p.Added)
			}
			if totalDel > 0 {
				telemetryNum(p, fmt.Sprintf("-%d", totalDel), p.Removed)
			}
		})
	})
	HairlineH(p)
}
