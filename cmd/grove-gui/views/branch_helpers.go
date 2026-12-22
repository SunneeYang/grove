package views

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"grove/cmd/grove-gui/theme"
	"grove/internal/app/remotepath"
	"grove/internal/core/model"
)

func checkedOutBranch(vm ViewModel) string {
	if vm.SelectedWorktree != nil {
		if vm.SelectedWorktree.IsDetached {
			return ""
		}
		return vm.SelectedWorktree.Branch
	}
	if vm.SelectedRepo != nil && !vm.SelectedRepo.Detached {
		return vm.SelectedRepo.Branch
	}
	return ""
}

func checkedOutDirty(vm ViewModel) bool {
	if vm.SelectedWorktree != nil && !vm.SelectedWorktree.IsMain {
		return vm.SelectedWorktree.IsDirty
	}
	r := vm.SelectedRepo
	return r != nil && r.StagedCount+r.UnstagedCount+r.UntrackedCount > 0
}

func branchWorktree(vm ViewModel, b model.BranchInfo) string {
	if vm.SelectedRepo == nil || b.IsRemote {
		return ""
	}
	for _, wt := range vm.SelectedRepo.Worktrees {
		if wt.Branch == b.Name && wt.Path != vm.SelectedWorktreePath && !wt.IsPrunable {
			return wt.Path
		}
	}
	return ""
}

type conflictConfirmKind uint8

const (
	confirmAbort conflictConfirmKind = iota
	confirmSkip
	confirmResolve
	confirmContinueExtra
)

type conflictSnapshotGuard struct {
	HostID        string
	WorktreePath  string
	OpKind        model.RepoOperationKind
	InProgress    bool
	CurrentSHA    string
	FileScoped    bool
	FilePath      string
	ConflictCode  string
	OursBlobOID   string
	TheirsBlobOID string
}

type conflictConfirmDialog struct {
	Kind        conflictConfirmKind
	Title       string
	TargetLabel string
	TargetMeta  string
	Consequence string
	ConfirmText string
	Danger      bool

	FilePath   string
	Resolution model.ConflictResolution
	ExtraFiles []string
	Guard      conflictSnapshotGuard
}

func canonicalConflictCodeString(code string) string {
	if _, _, ok := conflictAbsenceFromCode(code); ok {
		return strings.ToUpper(strings.TrimSpace(code))
	}
	return ""
}

func canonicalConflictCode(ch model.FileChange) string {
	if c := canonicalConflictCodeString(ch.ConflictCode); c != "" {
		return c
	}
	return canonicalConflictCodeString(ch.Status)
}

func findChangeByPath(vm ViewModel, path string) (model.FileChange, bool) {
	for _, ch := range vm.Changes {
		if ch.Path == path && vm.IsConflicted(ch) {
			return ch, true
		}
	}
	for _, ch := range vm.Changes {
		if ch.Path == path {
			return ch, true
		}
	}
	return model.FileChange{}, false
}

func captureConflictGuard(vm ViewModel, filePath string, c *model.ConflictDiff) conflictSnapshotGuard {
	g := conflictSnapshotGuard{
		HostID:       vm.ActiveHostID(),
		WorktreePath: vm.SelectedWorktreePath,
		OpKind:       vm.OperationState.Kind,
		InProgress:   vm.OperationState.InProgress,
		CurrentSHA:   vm.OperationState.CurrentSHA,
	}
	if filePath != "" {
		g.FileScoped = true
		g.FilePath = filePath
		if c != nil {
			g.ConflictCode = canonicalConflictCodeString(c.Code)
			g.OursBlobOID = c.Ours.BlobOID
			g.TheirsBlobOID = c.Theirs.BlobOID
		} else if vm.CurrentDiff != nil && vm.CurrentDiff.Path == filePath && vm.CurrentDiff.Conflict != nil {
			g.ConflictCode = canonicalConflictCodeString(vm.CurrentDiff.Conflict.Code)
			g.OursBlobOID = vm.CurrentDiff.Conflict.Ours.BlobOID
			g.TheirsBlobOID = vm.CurrentDiff.Conflict.Theirs.BlobOID
		}
		if g.ConflictCode == "" {
			if ch, ok := findChangeByPath(vm, filePath); ok {
				g.ConflictCode = canonicalConflictCode(ch)
			}
		}
	}
	return g
}

func conflictGuardMatches(vm ViewModel, g conflictSnapshotGuard) bool {
	if vm.ActiveHostID() != g.HostID ||
		vm.SelectedWorktreePath != g.WorktreePath ||
		vm.OperationState.Kind != g.OpKind ||
		vm.OperationState.InProgress != g.InProgress ||
		vm.OperationState.CurrentSHA != g.CurrentSHA {
		return false
	}
	if !g.FileScoped {
		return true
	}
	liveChange, foundChange := findChangeByPath(vm, g.FilePath)
	stillConflicted := (foundChange && vm.IsConflicted(liveChange)) ||
		(!foundChange && slices.Contains(vm.OperationState.ConflictFiles, g.FilePath))
	if !stillConflicted {
		return false
	}
	liveCode := ""
	if foundChange {
		liveCode = canonicalConflictCode(liveChange)
		if g.ConflictCode != "" {
			if !strings.EqualFold(liveCode, g.ConflictCode) {
				return false
			}
		} else if liveCode != "" {
			return false
		}
	}
	hasBoundOID := g.OursBlobOID != "" || g.TheirsBlobOID != ""
	curMatches := vm.CurrentDiff != nil && vm.CurrentDiff.Path == g.FilePath && vm.CurrentDiff.Conflict != nil
	if hasBoundOID {
		if !curMatches {
			return false
		}
		cur := vm.CurrentDiff.Conflict
		if cur.Ours.BlobOID != g.OursBlobOID || cur.Theirs.BlobOID != g.TheirsBlobOID {
			return false
		}
	}
	if curMatches {
		cur := vm.CurrentDiff.Conflict
		diffCode := canonicalConflictCodeString(cur.Code)
		if g.ConflictCode != "" && diffCode != "" && !strings.EqualFold(g.ConflictCode, diffCode) {
			return false
		}
		if liveCode != "" && diffCode != "" && !strings.EqualFold(liveCode, diffCode) {
			return false
		}
	}
	return true
}

func canConfirmConflict(splits *SplitState) bool {
	return splits != nil && splits.conflictConfirm != nil
}

func operationDisplayName(kind model.RepoOperationKind) (title, lower string) {
	switch kind {
	case model.OpRebase:
		return "Rebase", "rebase"
	case model.OpCherryPick:
		return "Cherry-pick", "cherry-pick"
	case model.OpRevert:
		return "Revert", "revert"
	default:
		return "Merge", "merge"
	}
}

func operationConflictCount(vm ViewModel) int {
	if n := len(vm.OperationState.ConflictFiles); n > 0 {
		return n
	}
	if !vm.OperationState.HasConflicts {
		return 0
	}
	n := 0
	for _, f := range vm.Changes {
		if vm.IsConflicted(f) {
			n++
		}
	}
	return n
}

func activeWorktreeLabel(vm ViewModel) string {
	repoName := ""
	if vm.SelectedRepo != nil {
		repoName = vm.SelectedRepo.Name
	}
	wtLabel := ""
	if vm.SelectedWorktree != nil && !vm.SelectedWorktree.IsMain {
		wtLabel = cmp.Or(vm.SelectedWorktree.Branch, remotepath.Base(vm.SelectedWorktree.Path))
	}
	if repoName != "" && wtLabel != "" {
		return repoName + " / " + wtLabel
	}
	if repoName != "" {
		return repoName
	}
	return remotepath.Base(vm.SelectedWorktreePath)
}

func openAbortConfirm(vm ViewModel, act Actions, splits *SplitState) {
	if act.AbortOperation == nil || !canConfirmConflict(splits) || !vm.OperationState.InProgress {
		return
	}
	opTitle, opLower := operationDisplayName(vm.OperationState.Kind)
	meta := activeWorktreeLabel(vm)
	if vm.OperationState.Kind == model.OpRebase && vm.RebaseStep > 0 && vm.RebaseTotal >= vm.RebaseStep {
		meta = fmt.Sprintf("%s · step %d/%d", meta, vm.RebaseStep, vm.RebaseTotal)
	}
	if vm.OperationState.OntoSHA != "" {
		meta += " · onto " + vm.OperationState.OntoSHA
	}
	splits.conflictConfirm.Set(&conflictConfirmDialog{
		Kind:        confirmAbort,
		Title:       fmt.Sprintf("Abort %s?", opTitle),
		TargetLabel: fmt.Sprintf("Abort %s in %s", opLower, cmp.Or(activeWorktreeLabel(vm), "repository")),
		TargetMeta:  meta,
		Consequence: fmt.Sprintf("Restores the repository to its pre-%s state. Unresolved conflict edits will be discarded.", opLower),
		ConfirmText: "Abort " + opTitle,
		Danger:      true,
		Guard:       captureConflictGuard(vm, "", nil),
	})
}

func openSkipConfirm(vm ViewModel, act Actions, splits *SplitState) {
	if act.SkipOperation == nil || !canConfirmConflict(splits) || !vm.OperationState.InProgress {
		return
	}
	opTitle, _ := operationDisplayName(vm.OperationState.Kind)
	commitLabel := "Current commit"
	if vm.OperationState.CurrentSHA != "" {
		commitLabel = vm.OperationState.CurrentSHA
		if vm.OperationState.CurrentSubject != "" {
			commitLabel += " · " + vm.OperationState.CurrentSubject
		}
	}
	splits.conflictConfirm.Set(&conflictConfirmDialog{
		Kind:        confirmSkip,
		Title:       "Skip Commit?",
		TargetLabel: commitLabel,
		TargetMeta:  fmt.Sprintf("%s in %s", opTitle, cmp.Or(activeWorktreeLabel(vm), "repository")),
		Consequence: "Drops this commit from the sequence and continues with the next step. Changes in this commit will not be applied.",
		ConfirmText: "Skip Commit",
		Danger:      true,
		Guard:       captureConflictGuard(vm, "", nil),
	})
}

func extraStagedFilesForContinue(vm ViewModel, splits *SplitState) []string {
	if splits == nil || len(splits.conflictOpFiles) == 0 {
		return nil
	}
	var extra []string
	for _, f := range vm.Changes {
		if f.Staged && !vm.IsConflicted(f) && !splits.conflictOpFiles[f.Path] {
			extra = append(extra, f.Path)
		}
	}
	return extra
}

func openContinueOrConfirm(vm ViewModel, act Actions, splits *SplitState) {
	if act.ContinueOperation == nil || !vm.OperationState.InProgress || vm.OperationState.HasConflicts {
		return
	}
	if extra := extraStagedFilesForContinue(vm, splits); len(extra) > 0 {
		if !canConfirmConflict(splits) {
			return
		}
		opTitle, _ := operationDisplayName(vm.OperationState.Kind)
		splits.conflictConfirm.Set(&conflictConfirmDialog{
			Kind:        confirmContinueExtra,
			Title:       fmt.Sprintf("Continue %s with Extra Staged Files?", opTitle),
			TargetLabel: fmt.Sprintf("%d extra staged file(s)", len(extra)),
			TargetMeta:  strings.Join(extra[:min(len(extra), 5)], ", "),
			Consequence: "These staged files were not part of the conflicted set and will be included when continuing the operation.",
			ConfirmText: "Continue " + opTitle,
			ExtraFiles:  extra,
			Guard:       captureConflictGuard(vm, "", nil),
		})
		return
	}
	act.ContinueOperation()
}

func openResolveConfirm(vm ViewModel, act Actions, splits *SplitState, dlg conflictConfirmDialog) {
	if act.ResolveConflict == nil && !(dlg.Resolution == model.ConflictMarkResolved && act.StageFile != nil) {
		return
	}
	if !canConfirmConflict(splits) {
		return
	}
	dlg.Kind = confirmResolve
	if !dlg.Guard.FileScoped {
		dlg.Guard = captureConflictGuard(vm, dlg.FilePath, nil)
	}
	splits.conflictConfirm.Set(&dlg)
}

func conflictBannerHeight(p theme.Palette) float32 {
	return max(theme.ConflictBannerHeight, p.SearchHeight+12)
}

func ConflictBanner(p theme.Palette, vm ViewModel, act Actions, splitsOpt ...*SplitState) {
	vmCopy := vm
	ConflictBannerLive(p, func() *ViewModel { return &vmCopy }, act, splitsOpt...)
}

func ConflictBannerLive(p theme.Palette, read func() *ViewModel, act Actions, splitsOpt ...*SplitState) {
	var splits *SplitState
	if len(splitsOpt) > 0 {
		splits = splitsOpt[0]
	}
	vm := *ui.Untrack(read)
	latestVM := func() ViewModel {
		if read != nil {
			if cur := read(); cur != nil {
				return *cur
			}
		}
		return vm
	}
	state := vm.OperationState
	isBusy := func() bool {
		cur := latestVM()
		return cur.SyncRunning || cur.BusyMessage != ""
	}
	canSkip := state.InProgress && (state.Kind == model.OpRebase || state.Kind == model.OpCherryPick || state.Kind == model.OpRevert)
	ready := state.InProgress && !state.HasConflicts
	opTitle, opLower := operationDisplayName(state.Kind)
	conflictCount := operationConflictCount(vm)
	showViewConflicts := (vm.MiddleTab != TabChanges || vm.SelectedStash != nil) && state.HasConflicts && act.SetMiddleTab != nil

	bg := p.BgPane
	railCol := p.Modified
	switch {
	case ready:
		alpha := float32(0.07)
		if p.Dark {
			alpha = 0.10
		}
		bg = p.BgPane.Mix(p.HealthOK, alpha)
		railCol = p.HealthOK
	case state.InProgress && state.HasConflicts:
		bg = p.BgPane.Mix(p.HealthWarn, 0.06)
		railCol = p.HealthWarn
	}

	fontScale := max(float32(1), p.FontBody/13.0)
	bannerEffW := ui.NewMemo(func() float32 {
		w := conflictBannerWidth(splits)
		if w <= 0 {
			return 0
		}
		return w / fontScale
	})

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(conflictBannerHeight(p)),
		s.Padding(0, 10, 0, 14),
		s.Gap(8),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Background(bg),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(p.BorderHairline),
		s.Overflow(s.Clip),
	).Children(func() {
		// Continuous 2px left status rail.
		ui.Box().IgnoreInput(true).Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2),
			s.Background(railCol),
		)

		ui.DynamicOn(func() uint8 {
			ew := bannerEffW.Get()
			if ew <= 0 {
				return 2
			}
			if showViewConflicts {
				ew -= 120
			}
			if ew < 460 {
				return 0 // ultra-compact (e.g. 960x600 at UIFontSize=18)
			}
			if ew < 560 {
				return 1 // compact (e.g. 1280x600 at UIFontSize=18)
			}
			return 2 // normal/wide
		}, func(bTier uint8) {
			switch {
			case ready:
				vecCheck(p.HealthOK)
				readyLabel := "Ready to continue"
				if bTier == 0 {
					readyLabel = "Ready"
				}
				ui.Text(readyLabel).Style(
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.HealthOK),
					s.SingleLine(true), s.NoShrink(true),
				)
				if state.Kind == model.OpRebase && vm.RebaseStep > 0 && vm.RebaseTotal >= vm.RebaseStep {
					ui.Text(fmt.Sprintf("%s %d/%d", opTitle, vm.RebaseStep, vm.RebaseTotal)).Style(
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true),
					)
					if bTier >= 1 && vm.RebaseTotal >= 2 && vm.RebaseTotal <= 10 {
						rebaseMicroStepper(p, vm.RebaseStep, vm.RebaseTotal, p.HealthOK)
					}
				} else if bTier >= 1 {
					ui.Text(opTitle).Style(
						s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.NoShrink(true),
					)
				}
				if bTier == 2 {
					operationCommitMeta(p, state)
				}

			case state.InProgress:
				vecWarnTriangle(p.HealthWarn).Label("▲")
				ui.Text(opTitle).Style(
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
					s.SingleLine(true), s.NoShrink(true),
				)
				if state.Kind == model.OpRebase && vm.RebaseStep > 0 && vm.RebaseTotal >= vm.RebaseStep {
					ui.Text(fmt.Sprintf("%d/%d", vm.RebaseStep, vm.RebaseTotal)).Style(
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true),
					)
					if bTier >= 1 && vm.RebaseTotal >= 2 && vm.RebaseTotal <= 10 {
						rebaseMicroStepper(p, vm.RebaseStep, vm.RebaseTotal, p.HealthWarn)
					}
				}
				countLabel := "Unresolved conflicts"
				if conflictCount == 1 {
					countLabel = "1 file unresolved"
				} else if conflictCount > 1 {
					countLabel = fmt.Sprintf("%d files unresolved", conflictCount)
				}
				if bTier == 0 && conflictCount > 0 {
					Badge(p, fmt.Sprintf("!%d", conflictCount), p.Modified, p.Modified.Alpha(0.14)).Tooltip(countLabel)
				} else {
					Badge(p, countLabel, p.Modified, p.Modified.Alpha(0.14))
				}
				if bTier == 2 {
					operationCommitMeta(p, state)
				}

			default:
				// No-Op (!InProgress && HasConflicts, e.g. stash pop / autostash conflict).
				vecStash(p.Modified)
				ui.Text("Unresolved conflicts").Style(
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
					s.SingleLine(true), s.NoShrink(true),
				)
				if conflictCount > 0 {
					fileWord := "files"
					if conflictCount == 1 {
						fileWord = "file"
					}
					Badge(p, fmt.Sprintf("%d %s", conflictCount, fileWord), p.Modified, p.Modified.Alpha(0.14))
				}
				if bTier >= 1 {
					ui.Text("No operation in progress. Resolve files, then review staged changes.").TooltipTruncated().Style(
						s.MinWidth(0), s.Shrink(1), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.Ellipsis("…"),
					)
				}
			}

			ui.Spacer()

			if showViewConflicts {
				ActionButton(p, "View Conflicts", BtnPrimary, false, func() {
					act.SetMiddleTab(TabChanges)
				})
			}

			if state.InProgress {
				continueLabel := "Continue"
				continueVariant := BtnSecondary
				continueTip := "Resolve all conflicts to continue"
				if ready {
					continueLabel = "Continue " + opTitle
					continueVariant = BtnPrimary
					continueTip = "Continue " + opTitle
				}
				continueDisabled := func() bool { return isBusy() || state.HasConflicts || act.ContinueOperation == nil }
				actionButton(func() theme.Palette { return p }, continueLabel, func() ButtonVariant { return continueVariant }, continueDisabled, func() {
					openContinueOrConfirm(latestVM(), act, splits)
				}).Tooltip(continueTip)

				if canSkip {
					skipLabel := "Skip commit…"
					if state.CurrentSHA != "" {
						skipLabel = fmt.Sprintf("Skip commit %s…", state.CurrentSHA)
					}
					skipDisabled := func() bool { return isBusy() || act.SkipOperation == nil || !canConfirmConflict(splits) }
					ui.ButtonBase().Label("More operation actions").Tooltip("More "+opLower+" actions").
						Disabled(skipDisabled).
						Style(
							s.Width(24), s.Height(p.SearchHeight), s.Align(s.Center), s.Justify(s.Center),
							s.Radius(theme.RadiusMd), s.Background(s.Transparent), s.NoShrink(true),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
							s.Disabled(s.Cursor(s.CursorDefault), s.Background(s.Transparent), s.Opacity(0.45)),
						).
						Menu(func(m *ui.Menu) {
							m.Item(skipLabel).Danger().Disabled(skipDisabled()).OnClick(func() {
								openSkipConfirm(latestVM(), act, splits)
							})
						}).
						Children(func() { vecMore(p.TextSecondary) })
				}

				if bTier >= 1 {
					toolbarDivider(p)
				}

				// Directly visible ghost Abort button (hover shows subtle RemovedBg).
				abortLabel := fmt.Sprintf("Abort %s…", opLower)
				abortPadX := float32(8)
				if bTier == 0 {
					abortPadX = 6
				}
				abortDisabled := func() bool { return isBusy() || act.AbortOperation == nil || !canConfirmConflict(splits) }
				ui.ButtonBase().Label(abortLabel).Tooltip(abortLabel).
					Disabled(abortDisabled).
					OnClick(func() { openAbortConfirm(latestVM(), act, splits) }).
					Style(
						s.Height(p.SearchHeight), s.Padding(0, abortPadX), s.Gap(4), s.Align(s.Center), s.Justify(s.Center),
						s.Radius(theme.RadiusMd), s.Background(s.Transparent), s.NoShrink(true),
						s.TextColor(p.Removed), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.RemovedBg)), s.Pressed(s.Background(p.Removed.Alpha(0.22))),
						s.Disabled(s.TextColor(p.TextMuted), s.Cursor(s.CursorDefault), s.Background(s.Transparent)),
					).
					Children(func() {
						ui.Text(abortLabel).Style(s.SingleLine(true))
					})
			}
		})
	})
}

func conflictBannerWidth(splits *SplitState) float32 {
	winW := ui.Current().Size().Get().Width
	if winW <= 0 || splits == nil {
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
	return max(0, avail)
}

func rebaseMicroStepper(p theme.Palette, step, total int, activeCol s.Color) {
	n := min(total, 5)
	// Map step/total onto n segments (1..n).
	activeIdx := 0
	if total > 0 && step > 0 {
		activeIdx = min(n-1, (step-1)*n/total)
	}
	ui.Row().Style(s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
		for i := range n {
			col := p.BorderStrong
			switch {
			case i < activeIdx:
				col = p.TextSecondary
			case i == activeIdx:
				col = activeCol
			}
			ui.Box().Style(s.Width(10), s.Height(3), s.Radius(1), s.Background(col), s.NoShrink(true))
		}
	})
}

func operationCommitMeta(p theme.Palette, state model.RepoOperationState) {
	if state.CurrentSHA == "" && state.CurrentSubject == "" {
		return
	}
	fullTip := strings.TrimSpace(state.CurrentSHA + " · " + state.CurrentSubject)
	if state.CurrentSHA == "" {
		fullTip = state.CurrentSubject
	} else if state.CurrentSubject == "" {
		fullTip = state.CurrentSHA
	}
	ui.Row().Style(s.MinWidth(0), s.Shrink(1), s.Align(s.Center), s.Gap(5), s.Overflow(s.Clip)).Children(func() {
		if state.CurrentSHA != "" {
			ui.Text(state.CurrentSHA).Tooltip(fullTip).Style(
				s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
				s.Padding(1, 4), s.Radius(theme.RadiusSm), s.Background(p.BgControl),
				s.SingleLine(true), s.NoShrink(true),
			)
		}
		if state.CurrentSubject != "" {
			ui.Text(state.CurrentSubject).Tooltip(fullTip).Style(
				s.MinWidth(0), s.Shrink(1), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
				s.SingleLine(true), s.Ellipsis("…"),
			)
		}
	})
}

func conflictConfirmModal(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState) {
	if splits == nil || splits.conflictConfirm == nil {
		return
	}
	ui.DynamicOn(func() *conflictConfirmDialog {
		return splits.conflictConfirm.Get()
	}, func(dlg *conflictConfirmDialog) {
		if dlg == nil {
			return
		}
		open := ui.NewSignal(true)
		closeDialog := func() { open.Set(false) }
		ui.Watch(open.Get, func(active, _ bool) {
			if !active && splits.conflictConfirm.Peek() == dlg {
				splits.conflictConfirm.Set(nil)
			}
		})
		// Auto-close confirmation modal whenever repository/operation/file snapshot drifts.
		ui.Watch(func() bool {
			cur := read()
			if cur == nil {
				return false
			}
			if !conflictGuardMatches(*cur, dlg.Guard) {
				return false
			}
			if dlg.Kind == confirmContinueExtra {
				if cur.OperationState.HasConflicts {
					return false
				}
			}
			return true
		}, func(valid, _ bool) {
			if !valid && splits.conflictConfirm.Peek() == dlg {
				splits.conflictConfirm.Set(nil)
			}
		})
		confirm := func() {
			cur := read()
			if cur == nil || !conflictGuardMatches(*cur, dlg.Guard) {
				splits.conflictConfirm.Set(nil)
				return
			}
			if dlg.Kind == confirmContinueExtra {
				if cur.OperationState.HasConflicts {
					splits.conflictConfirm.Set(nil)
					return
				}
				// Re-check extra staged files at confirm time; if additional files appeared, reopen with updated list.
				if extra := extraStagedFilesForContinue(*cur, splits); !slices.Equal(extra, dlg.ExtraFiles) {
					splits.conflictConfirm.Set(nil)
					openContinueOrConfirm(*cur, act, splits)
					return
				}
			}
			splits.conflictConfirm.Set(nil)
			switch dlg.Kind {
			case confirmAbort:
				safeCall(act.AbortOperation)
			case confirmSkip:
				safeCall(act.SkipOperation)
			case confirmContinueExtra:
				safeCall(act.ContinueOperation)
			case confirmResolve:
				if act.ResolveConflict != nil {
					act.ResolveConflict(dlg.FilePath, dlg.Resolution)
				} else if dlg.Resolution == model.ConflictMarkResolved && act.StageFile != nil {
					act.StageFile(dlg.FilePath)
				}
			}
		}
		ui.DialogBase(open, func(backdrop, panel ui.Element) {
			p := palette()
			backdrop.Style(s.Background(p.Backdrop), s.Padding(24))
			panel.Label(dlg.Title).Style(
				s.Width(436),
				s.MaxWidth(s.Fill),
				modalPanelChrome(palette),
			)
			tone := toneWarn
			if dlg.Danger {
				tone = toneDanger
			} else if dlg.Kind == confirmContinueExtra {
				tone = toneAccent
			}
			confirmVariant := BtnPrimary
			if dlg.Danger {
				confirmVariant = BtnDangerPrimary
			}
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				dialogHeader(p, dlg.Title, "", tone, vecWarnTriangle, false, closeDialog)
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 18, 20), s.Gap(12)).Children(func() {
					dialogTargetCard(p, func() {
						if dlg.TargetLabel != "" {
							ui.Text(dlg.TargetLabel).Tooltip(dlg.TargetLabel).Style(
								s.Font(theme.FontMono), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
								s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
							)
						}
						if dlg.TargetMeta != "" {
							ui.Text(dlg.TargetMeta).Tooltip(dlg.TargetMeta).Style(
								s.Font(theme.FontMono), s.FontSize(p.FontCaption),
								s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
							)
						}
					})
					if dlg.Consequence != "" {
						dialogNote(p, dlg.Consequence)
					}
				})
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(12, 20), s.Gap(8), s.Justify(s.End), s.Align(s.Center),
					s.Background(modalFooterBg(p)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					ActionButton(p, "Cancel", BtnSecondary, false, closeDialog).AutoFocus()
					ActionButton(p, cmp.Or(dlg.ConfirmText, "Confirm"), confirmVariant, false, confirm)
				})
			})
		})
	})
}

func selectAdjacentConflictFile(vm *ViewModel, act Actions, delta int) bool {
	if vm == nil || act.SelectFile == nil || vm.MiddleTab != TabChanges || vm.SelectedStash != nil {
		return false
	}
	var conflicts []string
	for _, f := range vm.Changes {
		if vm.IsConflicted(f) && !slices.Contains(conflicts, f.Path) {
			conflicts = append(conflicts, f.Path)
		}
	}
	if len(conflicts) == 0 {
		for _, p := range vm.OperationState.ConflictFiles {
			if !slices.Contains(conflicts, p) {
				conflicts = append(conflicts, p)
			}
		}
	}
	if len(conflicts) == 0 {
		return false
	}
	cur := slices.Index(conflicts, vm.SelectedFilePath)
	nextIdx := 0
	if cur >= 0 {
		nextIdx = (cur + delta + len(conflicts)) % len(conflicts)
	} else if delta < 0 {
		nextIdx = len(conflicts) - 1
	}
	act.SelectFile(conflicts[nextIdx], false)
	return true
}
