package views

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ChangesPane keeps folder state mounted across diff and repository refreshes.
func ChangesPane(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState) ui.Element {
	ctx := ui.Current()
	var unstagedHandle, stagedHandle fileTreeHandle
	return ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgPane }), s.Overflow(s.Clip))...).Children(func() {
		ui.Shortcut(ui.Cmd, ui.KeyA, func() {
			vm := read()
			if ctx.FocusTakesText() || workspaceModalOpen(vm) || splits.settingsOpen.Get() || vm.SettingsOpen || !localChangesEditable(vm) {
				return
			}
			if unstagedHandle.focusWithin != nil && unstagedHandle.focusWithin() {
				safeCall(unstagedHandle.selectAll)
				return
			}
			if stagedHandle.focusWithin != nil && stagedHandle.focusWithin() {
				safeCall(stagedHandle.selectAll)
				return
			}
			if vm.HasChangeSelection() {
				staged := vm.SelectedFileStaged
				if vm.HasMultiChangeSelection() {
					staged = vm.SelectedChangeStaged
				} else if vm.FileTreeMode && vm.SelectedFolderPath != "" {
					staged = vm.SelectedFolderStaged
				}
				if staged {
					safeCall(stagedHandle.selectAll)
				} else {
					safeCall(unstagedHandle.selectAll)
				}
			}
		})
		ui.DynamicOn(func() string { return read().SelectedWorktreePath }, func(path string) {
			if path == "" {
				unstagedHandle, stagedHandle = fileTreeHandle{}, fileTreeHandle{}
				ui.Dynamic(func() {
					EmptyState(palette(), "No repository selected", "Select a repository or worktree to inspect changes.")
				})
				return
			}
			allFiles := func(vm *ViewModel) []model.FileChange { return vm.Changes }
			results := fileFilterBar(read, palette, act, allFiles)
			var lastAllRev uint64
			var lastAll workingFiles
			all := ui.NewMemoFunc(func() workingFiles {
				vm := read()
				if vm.ChangesRevision != 0 && vm.ChangesRevision == lastAllRev {
					return lastAll
				}
				next := workingFileGroups(vm, vm.Changes)
				lastAllRev, lastAll = vm.ChangesRevision, next
				return next
			}, workingFiles.equal)
			var lastShownRev uint64
			var lastShownFiles []model.FileChange
			var lastShown workingFiles
			shown := ui.NewMemoFunc(func() workingFiles {
				vm, files := read(), results()
				if len(files) == len(vm.Changes) {
					lastShownRev, lastShownFiles, lastShown = vm.ChangesRevision, files, all.Get()
					return lastShown
				}
				if vm.ChangesRevision != 0 && vm.ChangesRevision == lastShownRev &&
					len(files) == len(lastShownFiles) && (len(files) == 0 || &files[0] == &lastShownFiles[0]) {
					return lastShown
				}
				next := workingFileGroups(vm, files)
				lastShownRev, lastShownFiles, lastShown = vm.ChangesRevision, files, next
				return next
			}, workingFiles.equal)
			ui.SplitVerticalPercent(splits.ChangesUnstagedPct, func() {
				unstagedHandle = changesSection(read, palette, act, splits, "Unstaged", "Stage All",
					func() string {
						vm := read()
						files := all.Get()
						base := "Stage all unstaged changes"
						if len(files.conflicts) > 0 {
							fileWord := "files"
							if len(files.conflicts) == 1 {
								fileWord = "file"
							}
							base = fmt.Sprintf("Stage all %d unstaged changes (excludes %d conflicted %s)", len(files.unstaged), len(files.conflicts), fileWord)
						} else if strings.TrimSpace(vm.FileFilter) != "" || len(results()) != len(vm.Changes) {
							base = "Stage all unstaged changes (including filtered)"
						}
						return ResolveShortcutsFor(vm).TooltipWithShortcut(base, CmdStageAll)
					},
					act.StageAll,
					func() (int, int) {
						files := all.Get()
						return len(files.unstaged), len(files.conflicts)
					},
					func() []fileGroup {
						files := shown.Get()
						return []fileGroup{{Title: "Conflicts", Files: files.conflicts}, {Files: files.unstaged, Editable: true}}
					})
			}, func() {
				stagedHandle = changesSection(read, palette, act, splits, "Staged", "Unstage All",
					func() string {
						vm := read()
						base := "Unstage all staged changes"
						if strings.TrimSpace(vm.FileFilter) != "" || len(results()) != len(vm.Changes) {
							base = "Unstage all staged changes (including filtered)"
						}
						return ResolveShortcutsFor(vm).TooltipWithShortcut(base, CmdUnstageAll)
					},
					act.UnstageAll,
					func() (int, int) { return len(all.Get().staged), 0 },
					func() []fileGroup { return []fileGroup{{Files: shown.Get().staged, Editable: true, Staged: true}} })
			}).Limits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).Reset(theme.ChangesUnstagedDefaultPct).Style(paneStyle...)
			changesMultiSelectBar(read, palette, act)
		})
	})
}

func changesMultiSelectBar(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	type batchState struct {
		palette        theme.Palette
		count          int
		staged         bool
		stageBlocked   bool
		discardBlocked bool
	}
	type resolveKey struct {
		rev        uint64
		changesPtr *model.FileChange
		changesLen int
		filesPtr   *string
		filesLen   int
		foldersPtr *string
		foldersLen int
		staged     bool
		treeMode   bool
	}
	var lastKey resolveKey
	var lastCount int
	var lastStaged bool
	var hasLast bool
	ui.DynamicOn(func() batchState {
		vm := read()
		if !vm.HasMultiChangeSelection() {
			hasLast = false
			return batchState{}
		}
		key := resolveKey{
			rev:        vm.ChangesRevision,
			changesLen: len(vm.Changes),
			filesLen:   len(vm.SelectedChangeFiles),
			foldersLen: len(vm.SelectedChangeFolders),
			staged:     vm.SelectedChangeStaged,
			treeMode:   vm.FileTreeMode,
		}
		if len(vm.Changes) > 0 {
			key.changesPtr = &vm.Changes[0]
		}
		if len(vm.SelectedChangeFiles) > 0 {
			key.filesPtr = &vm.SelectedChangeFiles[0]
		}
		if len(vm.SelectedChangeFolders) > 0 {
			key.foldersPtr = &vm.SelectedChangeFolders[0]
		}
		count, staged := lastCount, lastStaged
		if !hasLast || key.rev == 0 || key != lastKey {
			paths, st, _ := vm.ResolveSelectedChangeFiles()
			count, staged = len(paths), st
			lastKey, lastCount, lastStaged, hasLast = key, count, staged, true
		}
		if count <= 1 {
			return batchState{}
		}
		return batchState{
			palette:        palette(),
			count:          count,
			staged:         staged,
			stageBlocked:   changesWriteBlocked(vm),
			discardBlocked: actionsBlocked(vm),
		}
	}, func(st batchState) {
		if st.count <= 1 {
			return
		}
		p := st.palette
		btnStyle := s.Of(s.Height(max(20, p.SearchHeight-4)), s.Padding(0, 6), s.FontSize(p.FontCaption))
		clearSelection := func() {
			if act.SetChangeSelection == nil {
				return
			}
			vm := read()
			act.SetChangeSelection(nil, nil, st.staged, vm.SelectedFilePath)
		}
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(5, 8), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip),
			s.Background(p.BgControl), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			Badge(p, fmt.Sprintf("%d selected", st.count), p.TextSecondary, p.BgPane)
			ui.Spacer()
			if !st.staged {
				ActionButton(p, fmt.Sprintf("Stage %d", st.count), BtnPrimary, st.stageBlocked || act.StageFiles == nil, func() {
					if paths, staged, _ := read().ResolveSelectedChangeFiles(); !staged && len(paths) > 0 {
						act.StageFiles(paths)
					}
				}).Style(btnStyle)
				ActionButton(p, "Discard…", BtnDanger, st.discardBlocked || act.RequestDiscardFiles == nil, func() {
					if paths, staged, label := read().ResolveSelectedChangeFiles(); !staged && len(paths) > 0 {
						act.RequestDiscardFiles(paths, label)
					}
				}).Style(btnStyle)
			} else {
				ActionButton(p, fmt.Sprintf("Unstage %d", st.count), BtnSecondary, st.stageBlocked || act.UnstageFiles == nil, func() {
					if paths, staged, _ := read().ResolveSelectedChangeFiles(); staged && len(paths) > 0 {
						act.UnstageFiles(paths)
					}
				}).Style(btnStyle)
			}
			MiniAction(p, "", "Clear selection", false, clearSelection, vecClose).Disabled(act.SetChangeSelection == nil)
		})
	})
}

func changesSection(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, title, label string, tooltip func() string, onClick func(), counts func() (int, int), groups func() []fileGroup) fileTreeHandle {
	var handle fileTreeHandle
	ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...).Children(func() {
		header := ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(max(26, palette().SearchHeight+2)) }),
			s.NoShrink(true), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.Background(func() s.Color { return palette().BgControl }), s.BorderColor(func() s.Color { return palette().BorderHairline }),
		)
		if title == "Unstaged" {
			header.ContextMenu(func(m *ui.Menu) {
				n, _ := counts()
				vm := read()
				m.Item("Stage All").Disabled(n == 0 || changesWriteBlocked(vm) || onClick == nil).OnClick(onClick)
				m.Item("Discard All Unstaged…").Danger().Disabled(n == 0 || actionsBlocked(vm) || act.RequestDiscardFolder == nil).
					OnClick(func() { act.RequestDiscardFolder("") })
			})
		}
		header.Children(func() {
			ui.Dynamic(func() {
				p := palette()
				ui.Text(title).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
				n, conflicts := counts()
				if n > 0 {
					Badge(p, fmt.Sprint(n), p.TextSecondary, p.BgPane).Tooltip(fmt.Sprintf("%d non-conflicted unstaged files", n))
				}
				if conflicts > 0 {
					Badge(p, fmt.Sprintf("!%d", conflicts), p.Modified, p.Modified.Alpha(0.14)).
						Tooltip(fmt.Sprintf("%d unresolved conflicts (excluded from Stage All)", conflicts))
				}
			})
			ui.Spacer()
			actionButton(palette, label, func() ButtonVariant { return BtnSecondary }, func() bool {
				n, _ := counts()
				return n == 0 || changesWriteBlocked(read()) || onClick == nil
			}, onClick).Tooltip(tooltip)
		})
		handle = fileTreeList(read, palette, act, newCollapsedFolders(), func() bool {
			return slices.ContainsFunc(groups(), func(group fileGroup) bool { return len(group.Files) != 0 })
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
		}, splits)
	})
	return handle
}

func ungroupedFiles(_ *ViewModel, files []model.FileChange) []fileGroup {
	return []fileGroup{{Files: files}}
}

type workingFiles struct {
	conflicts, unstaged, staged []model.FileChange
}

func (f workingFiles) equal(other workingFiles) bool {
	return sameFileChanges(f.conflicts, other.conflicts) && sameFileChanges(f.unstaged, other.unstaged) && sameFileChanges(f.staged, other.staged)
}

func workingFileGroups(vm *ViewModel, files []model.FileChange) workingFiles {
	var groups workingFiles
	for _, f := range files {
		switch {
		case vm.IsConflicted(f):
			if f.Status == "" {
				f.Status = "U"
			}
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

func (vm *ViewModel) HasFolderChanges(dir string, staged bool) bool {
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		return false
	}
	prefix := dir + "/"
	return slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool {
		return f.Staged == staged && !vm.IsConflicted(f) && strings.HasPrefix(f.Path, prefix)
	})
}

func (vm *ViewModel) HasMultiChangeSelection() bool {
	return len(vm.SelectedChangeFiles) > 0 || len(vm.SelectedChangeFolders) > 0
}

type selectedFileSetEntry struct {
	rev   uint64
	ptr   *string
	n     int
	first string
	last  string
	set   map[string]struct{}
}

var selectedFileSetCache atomic.Pointer[selectedFileSetEntry]

func (vm *ViewModel) IsChangeFileSelected(path string, staged bool) bool {
	if vm.HasMultiChangeSelection() {
		if staged != vm.SelectedChangeStaged {
			return false
		}
		files := vm.SelectedChangeFiles
		if len(files) <= 4 {
			return slices.Contains(files, path)
		}
		ptr := &files[0]
		n := len(files)
		first, last := files[0], files[n-1]
		entry := selectedFileSetCache.Load()
		if entry == nil || entry.rev != vm.ChangesRevision || entry.ptr != ptr || entry.n != n || entry.first != first || entry.last != last {
			set := make(map[string]struct{}, n)
			for _, f := range files {
				set[f] = struct{}{}
			}
			entry = &selectedFileSetEntry{rev: vm.ChangesRevision, ptr: ptr, n: n, first: first, last: last, set: set}
			selectedFileSetCache.Store(entry)
		}
		_, ok := entry.set[path]
		return ok
	}
	return path == vm.SelectedFilePath && staged == vm.SelectedFileStaged
}

func (vm *ViewModel) IsChangeFolderSelected(dir string, staged bool) bool {
	if vm.HasMultiChangeSelection() {
		return staged == vm.SelectedChangeStaged && slices.Contains(vm.SelectedChangeFolders, dir)
	}
	return dir == vm.SelectedFolderPath && staged == vm.SelectedFolderStaged
}

func (vm *ViewModel) HasChangeSelection() bool {
	return vm.HasMultiChangeSelection() || (vm.FileTreeMode && vm.SelectedFolderPath != "") || vm.SelectedFilePath != ""
}

// ResolveSelectedChangeFiles returns all unique non-conflicted change paths covered by the active
// Changes selection (single file, single folder, or multi-selection), along with its Staged side and discard label.
func (vm *ViewModel) ResolveSelectedChangeFiles() (paths []string, staged bool, label string) {
	if vm.HasMultiChangeSelection() {
		staged = vm.SelectedChangeStaged
		fileSet := make(map[string]bool, len(vm.SelectedChangeFiles))
		for _, p := range vm.SelectedChangeFiles {
			fileSet[p] = true
		}
		var prefixes []string
		if vm.FileTreeMode {
			for _, dir := range vm.SelectedChangeFolders {
				if trimmed := strings.TrimSuffix(dir, "/"); trimmed != "" {
					prefixes = append(prefixes, trimmed+"/")
				}
			}
		}
		seen := make(map[string]bool)
		for _, f := range vm.Changes {
			if f.Staged != staged || vm.IsConflicted(f) || seen[f.Path] {
				continue
			}
			matched := fileSet[f.Path]
			if !matched {
				for _, prefix := range prefixes {
					if strings.HasPrefix(f.Path, prefix) {
						matched = true
						break
					}
				}
			}
			if matched {
				seen[f.Path] = true
				paths = append(paths, f.Path)
			}
		}
		if len(paths) == 0 {
			return nil, staged, ""
		}
		if len(vm.SelectedChangeFolders) == 0 && len(paths) == 1 {
			return paths, staged, ""
		}
		if len(vm.SelectedChangeFiles) == 0 && len(vm.SelectedChangeFolders) == 1 {
			return paths, staged, strings.TrimSuffix(vm.SelectedChangeFolders[0], "/")
		}
		return paths, staged, "Selected Files"
	}
	if vm.FileTreeMode && vm.SelectedFolderPath != "" {
		dir := strings.TrimSuffix(vm.SelectedFolderPath, "/")
		prefix := dir + "/"
		staged = vm.SelectedFolderStaged
		for _, f := range vm.Changes {
			if f.Staged == staged && !vm.IsConflicted(f) && strings.HasPrefix(f.Path, prefix) {
				paths = append(paths, f.Path)
			}
		}
		return paths, staged, dir
	}
	if vm.SelectedFilePath != "" {
		staged = vm.SelectedFileStaged
		for _, f := range vm.Changes {
			if f.Path == vm.SelectedFilePath && f.Staged == staged && !vm.IsConflicted(f) {
				return []string{f.Path}, staged, ""
			}
		}
	}
	return nil, false, ""
}

func stageSelectedChanges(vm *ViewModel, act Actions) bool {
	if !localChangesEditable(vm) {
		return false
	}
	if !vm.HasMultiChangeSelection() {
		if vm.FileTreeMode && vm.SelectedFolderPath != "" {
			if !vm.HasFolderChanges(vm.SelectedFolderPath, vm.SelectedFolderStaged) {
				return false
			}
			if vm.SelectedFolderStaged {
				if act.UnstageFolder != nil {
					act.UnstageFolder(vm.SelectedFolderPath)
					return true
				}
			} else if act.StageFolder != nil {
				act.StageFolder(vm.SelectedFolderPath)
				return true
			}
			return false
		}
		if vm.SelectedFilePath != "" {
			for _, f := range vm.Changes {
				if f.Path == vm.SelectedFilePath && f.Staged == vm.SelectedFileStaged && !vm.IsConflicted(f) {
					if f.Staged {
						if act.UnstageFile != nil {
							act.UnstageFile(f.Path)
							return true
						}
					} else if act.StageFile != nil {
						act.StageFile(f.Path)
						return true
					}
					return false
				}
			}
		}
		return false
	}
	paths, staged, _ := vm.ResolveSelectedChangeFiles()
	if len(paths) == 0 {
		return false
	}
	if staged {
		if act.UnstageFiles != nil {
			act.UnstageFiles(paths)
			return true
		}
		if len(paths) == 1 && act.UnstageFile != nil {
			act.UnstageFile(paths[0])
			return true
		}
		return false
	}
	if act.StageFiles != nil {
		act.StageFiles(paths)
		return true
	}
	if len(paths) == 1 && act.StageFile != nil {
		act.StageFile(paths[0])
		return true
	}
	return false
}

func discardSelectedChanges(vm *ViewModel, act Actions) bool {
	if !localChangesOpen(vm) {
		return false
	}
	if !vm.HasMultiChangeSelection() {
		if vm.FileTreeMode && vm.SelectedFolderPath != "" {
			if !vm.SelectedFolderStaged && vm.HasFolderChanges(vm.SelectedFolderPath, false) && act.RequestDiscardFolder != nil {
				act.RequestDiscardFolder(vm.SelectedFolderPath)
				return true
			}
			return false
		}
		if vm.SelectedFilePath != "" && !vm.SelectedFileStaged {
			for _, f := range vm.Changes {
				if f.Path == vm.SelectedFilePath && !f.Staged && !vm.IsConflicted(f) {
					if act.RequestDiscard != nil {
						act.RequestDiscard(f.Path)
						return true
					}
					return false
				}
			}
		}
		return false
	}
	paths, staged, label := vm.ResolveSelectedChangeFiles()
	if staged || len(paths) == 0 {
		return false
	}
	if len(paths) == 1 && label == "" && act.RequestDiscard != nil {
		act.RequestDiscard(paths[0])
		return true
	}
	if act.RequestDiscardFiles != nil {
		act.RequestDiscardFiles(paths, label)
		return true
	}
	return false
}

func stagedChangeCount(vm *ViewModel) int {
	if vm.ChangesRevision != 0 {
		return vm.StagedChangeCount
	}
	n := 0
	for _, f := range vm.Changes {
		if f.Staged && !vm.IsConflicted(f) {
			n++
		}
	}
	return n
}

func hasStagedChanges(vm *ViewModel) bool {
	if vm.ChangesRevision != 0 {
		return vm.StagedChangeCount > 0
	}
	for _, f := range vm.Changes {
		if f.Staged && !vm.IsConflicted(f) {
			return true
		}
	}
	return false
}

func (vm *ViewModel) CanCommit() bool {
	return localChangesOpen(vm) && !vm.Committing && strings.TrimSpace(vm.CommitSubject) != "" && (vm.Amend || hasStagedChanges(vm))
}

func headCommitForAmend(vm *ViewModel) *model.CommitItem {
	if vm == nil {
		return nil
	}
	var head *model.CommitItem
	for i := range vm.Commits {
		if vm.Commits[i].Graph != nil && vm.Commits[i].Graph.IsHead {
			head = &vm.Commits[i]
			break
		}
	}
	if head == nil && len(vm.Commits) > 0 {
		head = &vm.Commits[0]
	}
	if d := vm.SelectedCommitDetail; d != nil {
		isDetailHead := (d.Graph != nil && d.Graph.IsHead) ||
			slices.ContainsFunc(d.Refs, func(ref string) bool { return ref == "HEAD" || strings.HasPrefix(ref, "HEAD -> ") }) ||
			(head != nil && head.Hash != "" && d.Hash == head.Hash)
		if isDetailHead && (head == nil || (strings.TrimSpace(head.Body) == "" && strings.TrimSpace(d.Body) != "")) {
			return d
		}
	}
	return head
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
	var lastStagedRev uint64
	var lastStagedCount int
	var hasStagedCache bool
	stagedCount := ui.NewMemo(func() int {
		vm := read()
		if hasStagedCache && vm.ChangesRevision != 0 && vm.ChangesRevision == lastStagedRev {
			return lastStagedCount
		}
		n := stagedChangeCount(vm)
		lastStagedRev, lastStagedCount, hasStagedCache = vm.ChangesRevision, n, true
		return n
	})
	canCommit := ui.NewMemo(func() bool {
		vm := read()
		return localChangesOpen(vm) && !vm.Committing && strings.TrimSpace(vm.CommitSubject) != "" && (vm.Amend || stagedCount.Get() > 0)
	})

	ui.DynamicOn(func() bool { return read().OperationState.InProgress }, func(inProgress bool) {
		if inProgress {
			type lockStripKey struct {
				palette       theme.Palette
				opKind        model.RepoOperationKind
				hasConflicts  bool
				conflictCount int
				stagedCount   int
			}
			ui.DynamicOn(func() lockStripKey {
				vm := read()
				return lockStripKey{
					palette:       palette(),
					opKind:        vm.OperationState.Kind,
					hasConflicts:  vm.OperationState.HasConflicts,
					conflictCount: operationConflictCount(*vm),
					stagedCount:   stagedCount.Get(),
				}
			}, func(key lockStripKey) {
				p := key.palette
				opTitle, _ := operationDisplayName(key.opKind)
				ui.Row().Style(
					s.Width(s.Fill), s.Height(44), s.Padding(0, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
					s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					if key.hasConflicts {
						vecLock(p.TextSecondary)
						conflictWord := "conflicts"
						if key.conflictCount == 1 {
							conflictWord = "conflict"
						}
						msg := fmt.Sprintf("%s in progress · resolve %d %s to continue", opTitle, max(1, key.conflictCount), conflictWord)
						ui.Text(msg).TooltipTruncated().Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
							s.SingleLine(true), s.Ellipsis("…"),
						)
						return
					}
					vecCheck(p.HealthOK)
					stagedLabel := "no staged files"
					if key.stagedCount == 1 {
						stagedLabel = "1 staged file"
					} else if key.stagedCount > 1 {
						stagedLabel = fmt.Sprintf("%d staged files", key.stagedCount)
					}
					ui.Text("All conflicts resolved · "+stagedLabel).TooltipTruncated().Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.Ellipsis("…"),
					)
					if key.stagedCount > 0 && act.SelectFile != nil {
						ui.ButtonBase().Label("Review staged").Tooltip("Select first staged file for review").
							OnClick(func() {
								vm := read()
								for _, f := range vm.Changes {
									if f.Staged && !vm.IsConflicted(f) {
										act.SelectFile(f.Path, true)
										return
									}
								}
							}).
							Style(
								s.Padding(3, 6), s.Radius(theme.RadiusSm), s.NoShrink(true), s.Cursor(s.CursorPointer),
								s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
							).
							Children(func() {
								ui.Text("Review staged").Style(
									s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.Accent), s.SingleLine(true),
								)
							})
					}
				})
			})
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(6), s.NoShrink(true),
			s.Background(func() s.Color { return palette().BgPane }),
		).Children(func() {
			type guardrailKey struct {
				palette       theme.Palette
				hasConflicts  bool
				conflictCount int
			}
			ui.DynamicOn(func() guardrailKey {
				vm := read()
				return guardrailKey{
					palette:       palette(),
					hasConflicts:  vm.OperationState.HasConflicts,
					conflictCount: operationConflictCount(*vm),
				}
			}, func(key guardrailKey) {
				if !key.hasConflicts {
					return
				}
				p := key.palette
				conflictWord := "conflicts"
				if key.conflictCount == 1 {
					conflictWord = "conflict"
				}
				msg := fmt.Sprintf("%d %s blocking Commit · resolve above to unlock", max(1, key.conflictCount), conflictWord)
				ui.Row().Style(
					s.Width(s.Fill), s.Height(26), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
					s.Radius(theme.RadiusSm), s.Background(p.BgPane.Mix(p.HealthWarn, 0.08)),
					s.BorderWidth(1), s.BorderColor(p.HealthWarn.Alpha(0.28)),
				).Children(func() {
					vecWarnTriangle(p.Modified)
					ui.Text(msg).TooltipTruncated().Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
						s.TextColor(p.Modified), s.SingleLine(true), s.Ellipsis("…"),
					)
				})
			})
			type dockHeaderKey struct {
				palette  theme.Palette
				branch   string
				detached bool
				staged   int
				amending bool
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				ui.DynamicOn(func() dockHeaderKey {
					vm := read()
					branch := checkedOutBranch(*vm)
					detached := (vm.SelectedWorktree != nil && (vm.SelectedWorktree.IsDetached || branch == "")) ||
						(vm.SelectedWorktree == nil && vm.SelectedRepo != nil && (vm.SelectedRepo.Detached || branch == ""))
					return dockHeaderKey{
						palette:  palette(),
						branch:   branch,
						detached: detached,
						staged:   stagedCount.Get(),
						amending: amend.Get(),
					}
				}, func(key dockHeaderKey) {
					p := key.palette
					if key.detached {
						Badge(p, "Detached HEAD", p.Modified, p.Modified.Alpha(.14))
					} else if key.branch != "" {
						ui.Row().Style(s.MinWidth(0), s.Shrink(1), s.Align(s.Center), s.Gap(4)).Children(func() {
							scaledBranchIcon(max(11, p.FontCaption), p.TextMuted)
							ui.Text(key.branch).Style(
								s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
								s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"),
							)
						})
					}
					ui.Spacer()
					if key.amending {
						Badge(p, "Amending HEAD", p.Modified, p.Modified.Alpha(.14))
					}
					switch {
					case key.staged > 0:
						Badge(p, fmt.Sprintf("%d staged", key.staged), p.StagedBadge, p.StagedBadgeBg)
					case !key.amending:
						ui.Text("No staged files").Style(
							s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
							s.SingleLine(true), s.NoShrink(true),
						)
					}
				})
			})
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
					type countKey struct {
						palette  theme.Palette
						severity uint8 // 0=empty, 1=normal, 2=>50, 3=>72
					}
					ui.DynamicOn(func() countKey {
						n := utf8.RuneCountInString(subject.Get())
						var sev uint8
						switch {
						case n > 72:
							sev = 3
						case n > 50:
							sev = 2
						case n > 0:
							sev = 1
						}
						return countKey{palette(), sev}
					}, func(key countKey) {
						if key.severity == 0 {
							return
						}
						p := key.palette
						fg, tip := p.TextMuted, ""
						switch key.severity {
						case 3:
							fg = p.Danger
							tip = "Git recommends keeping commit subjects within 50–72 characters"
						case 2:
							fg = p.Modified
						}
						ui.Text(func() string { return fmt.Sprint(utf8.RuneCountInString(subject.Get())) }).Tooltip(tip).Style(s.Padding(0, 8, 0, 4), s.NoShrink(true), s.Font(theme.FontMono),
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
				amendBlocked := func() bool {
					vm := read()
					return vm.OperationState.HasConflicts || vm.OperationState.InProgress
				}
				ui.Checkbox(amend, "Amend").
					Disabled(amendBlocked).
					OnChange(func() {
						if amendBlocked() {
							amend.Set(read().Amend)
							return
						}
						checked := amend.Get()
						if act.SetAmend != nil {
							act.SetAmend(checked)
						}
						if checked && strings.TrimSpace(subject.Get()) == "" && strings.TrimSpace(description.Get()) == "" {
							if head := headCommitForAmend(read()); head != nil {
								if head.Subject != "" {
									subject.Set(head.Subject)
									subjectChanged()
								}
								if strings.TrimSpace(head.Body) != "" {
									description.Set(head.Body)
									descriptionChanged()
								}
							}
						}
					}).
					Style(s.FontSize(func() float32 { return palette().FontCaption }), s.TextColor(func() s.Color { return palette().TextSecondary }))
				ui.Spacer()
				ui.Row().Style(s.Align(s.Center), s.NoShrink(true), s.Radius(theme.RadiusMd), s.Overflow(s.Clip)).Children(func() {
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
							func() bool { return !canCommit.Get() }, act.Commit).
							Style(s.Radius(theme.RadiusMd, 0, 0, theme.RadiusMd), s.BorderWidth(0)).
							Tooltip(func() string { return ResolveShortcutsFor(read()).TooltipWithShortcut(label, CmdCommit) })
					})
					ui.Box().Style(s.Width(1), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							p := palette()
							op := float32(1)
							if !canCommit.Get() {
								op = 0.45
							}
							return s.Of(s.Background(p.AccentFill), s.Opacity(op))
						}),
					).Children(func() {
						ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Margin(4, 0),
							s.Background(func() s.Color {
								p := palette()
								if p.Dark {
									return p.AccentText.Alpha(.25)
								}
								return p.TextInverse.Alpha(.28)
							}))
					})
					ui.Dynamic(func() {
						p := palette()
						fg := p.TextInverse
						if p.Dark {
							fg = p.AccentText
						}
						styledActionButton(palette, func() ButtonVariant { return BtnPrimary }, func() bool { return !canCommit.Get() }, nil).
							Label("Commit options").
							Tooltip("Commit options").
							Style(s.Padding(0, 6), s.Width(max(22, p.SearchHeight-2)), s.Radius(0, theme.RadiusMd, theme.RadiusMd, 0), s.BorderWidth(0)).
							Menu(func(m *ui.Menu) {
								vm := read()
								shortcuts := ResolveShortcutsFor(vm)
								primary := "Commit"
								if vm.Amend {
									primary = "Amend Commit"
								}
								can := canCommit.Get()
								commitItem := m.Item(primary).
									Disabled(!can || act.Commit == nil).
									OnClick(func() { safeCall(act.Commit) })
								if k := shortcuts.Binding(CmdCommit); !k.IsZero() {
									commitItem.Shortcut(k.Mods, k.Key)
								}
								pushItem := m.Item("Commit & Push").
									Disabled(!can || act.CommitAndPush == nil).
									OnClick(func() { safeCall(act.CommitAndPush) })
								if k := shortcuts.Binding(CmdCommitAndPush); !k.IsZero() {
									pushItem.Shortcut(k.Mods, k.Key)
								}
							}).
							Children(func() { icDown.at(max(10, p.FontCaption-1), fg) })
					})
				})
			})
		})
	})
}
