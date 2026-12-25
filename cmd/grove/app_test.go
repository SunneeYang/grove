package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

func press(m *app, value string) tea.Cmd {
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)})
	return cmd
}

func special(m *app, key tea.KeyType) tea.Cmd {
	_, cmd := m.Update(tea.KeyMsg{Type: key})
	return cmd
}

func drain(t *testing.T, m *app, initial tea.Cmd) {
	t.Helper()
	m.toastTimer = nil
	queue := []tea.Cmd{initial}
	for count := 0; len(queue) > 0; count++ {
		if count >= 80 {
			t.Fatal("commands did not settle")
		}
		cmd := queue[0]
		queue = queue[1:]
		if cmd == nil {
			continue
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		_, next := m.Update(msg)
		queue = append(queue, next)
	}
}

func keys(t *testing.T, m *app, values ...string) {
	t.Helper()
	specialKeys := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab,
		"space": tea.KeySpace, "ctrl+r": tea.KeyCtrlR, "ctrl+u": tea.KeyCtrlU, "down": tea.KeyDown, "up": tea.KeyUp,
	}
	for _, value := range values {
		if k, ok := specialKeys[value]; ok {
			drain(t, m, special(m, k))
			continue
		}
		drain(t, m, press(m, value))
	}
}

func appFixture(t *testing.T, group string) (testWorkspace, *app) {
	t.Helper()
	w := newTestWorkspace(t)
	m := newApp(t.Context(), w.cfg, w.svc, w.bus, group)
	drain(t, m, m.Init())
	return w, m
}

func chooseRef(t *testing.T, m *app, kind, name string) {
	t.Helper()
	keys(t, m, "2", "<")
	index := slices.IndexFunc(m.refRows(), func(r refRow) bool { return r.kind == kind && r.name == name })
	if index < 0 {
		t.Fatalf("ref row not found: %s %s", kind, name)
	}
	for range index {
		keys(t, m, "j")
	}
}

func selectFile(t *testing.T, m *app, path string, staged bool) {
	t.Helper()
	for i, row := range m.stage.fileRows() {
		if row.file < 0 {
			continue
		}
		f := m.stage.files[row.file]
		if f.Path == path && f.Staged == staged {
			keys(t, m, "<")
			for range i {
				keys(t, m, "j")
			}
			return
		}
	}
	t.Fatalf("file %q staged=%t missing: %+v", path, staged, m.stage.files)
}

func TestTUILandingSearchCompareAndFocus(t *testing.T) {
	w, m := appFixture(t, "")
	if m.active.target() != w.dirty || m.stage.mode != stageCommits || m.stage.sort != model.SortByDate {
		t.Fatalf("initial target/stage: %q, %+v", m.active.target(), m.stage)
	}
	head, err := w.svc.Branch.ResolveRefSHA(t.Context(), w.dirty, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.selectedCommit(); got.Hash != head || got.Graph == nil || !got.Graph.IsHead || len(m.stage.lines) == 0 || m.stage.detail.Hash != head {
		t.Fatalf("HEAD and inspector were not loaded: %+v / %+v", got, m.stage.patch)
	}
	keys(t, m, "3", "/")
	keys(t, m, head[:8], "enter")
	if len(m.stage.commits) != 1 || m.selectedCommit().Hash != head {
		t.Fatalf("SHA search: %+v", m.stage.commits)
	}
	keys(t, m, "esc", "1", "g")
	if m.focus != paneWorkspaces || m.group != "alpha" {
		t.Fatalf("focus/group: %v %q", m.focus, m.group)
	}
	keys(t, m, "g")
	if m.group != "beta" {
		t.Fatalf("group: %q", m.group)
	}
	keys(t, m, "0", "2")
	if m.focus != paneRefs || m.group != "" {
		t.Fatalf("focus/group: %v %q", m.focus, m.group)
	}
	keys(t, m, "3", "i", "tab")
	if m.focus != paneStage || m.stage.focus != stageDiff {
		t.Fatalf("metadata focus: %v", m.stage.focus)
	}
	assertContains(t, ansi.Strip(m.View()), head, "Initial commit")
	keys(t, m, "i", "1", "/", "bta mn", "enter")
	if m.current().target() != w.clean {
		t.Fatalf("fuzzy search result: %q", m.current().target())
	}
	keys(t, m, "enter")
	if m.active.target() != w.clean || m.focus != paneStage {
		t.Fatalf("repo activation: %q", m.active.target())
	}

	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst second=true\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	second, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Second commit"})
	if err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	if m.selectedCommit().Hash != second {
		t.Fatalf("after refresh got %s", m.selectedCommit().Hash)
	}
	keys(t, m, "v", "j", "v")
	if m.stage.a.sha != second || m.stage.b.sha != head || len(m.stage.files) != 1 {
		t.Fatalf("compare: %+v %+v %+v", m.stage.a, m.stage.b, m.stage.files)
	}
	assertContains(t, ansi.Strip(m.View()), "[A]", "[B]", "Comparing", "baseline.go")
	keys(t, m, "X")
	if m.stage.a.sha != head || m.stage.b.sha != second {
		t.Fatal("compare did not swap")
	}
	keys(t, m, "esc", "s")
	if m.stage.a.sha != "" || m.stage.b.sha != "" || m.stage.sort != model.SortByTopo {
		t.Fatal("clear or sort failed")
	}
}

func TestTUICheckoutStashAndWorktreeGuards(t *testing.T) {
	w, m := appFixture(t, "alpha")
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.dirty, "topic", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	tree, err := w.svc.Worktree.Create(t.Context(), w.dirty, worktree.CreateOptions{Branch: "feature/sidebar", NewBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	chooseRef(t, m, "branch", "feature/sidebar")
	keys(t, m, "space")
	assertContains(t, ansi.Strip(m.View()), "Jump to Worktree", "feature/sidebar")
	keys(t, m, "enter")
	if m.active.target() != tree.Path || m.stage.mode != stageCommits || m.stage.detail.Hash != tree.HeadSHA {
		t.Fatalf("jump did not load linked HEAD: %q %+v", m.active.target(), m.stage.detail)
	}
	keys(t, m, "1", "W", "space", "j", "j")
	if m.current().target() != tree.Path {
		t.Fatalf("worktree roster: %q", m.current().target())
	}
	keys(t, m, "k", "k", "enter")
	chooseRef(t, m, "branch", "topic")
	keys(t, m, "space")
	assertContains(t, ansi.Strip(m.View()), "Stash & Switch", "3 local changes", "Include untracked", "Reapply changes after switching")
	// Default reapplies changes and drops the auto-stash cleanly.
	keys(t, m, "enter")
	if m.data.branch != "topic" || !m.data.dirty || len(m.data.stashes) != 0 {
		t.Fatalf("stash/reapply: branch=%s dirty=%v stashes=%+v", m.data.branch, m.data.dirty, m.data.stashes)
	}
	keys(t, m, "esc")
	// Toggle reapply off with 'a' and switch back to main to verify stash-only + stash preview + pop.
	chooseRef(t, m, "branch", "main")
	keys(t, m, "space")
	keys(t, m, "a", "enter")
	if m.data.branch != "main" || m.data.dirty || len(m.data.stashes) != 1 || m.cfg.UI.StashSwitchReapply {
		t.Fatalf("stash/switch without reapply: branch=%s dirty=%v stashes=%+v reapply=%v", m.data.branch, m.data.dirty, m.data.stashes, m.cfg.UI.StashSwitchReapply)
	}
	keys(t, m, "esc")
	item := m.data.stashes[0]
	chooseRef(t, m, "stash", item.Ref+" "+item.Message)
	keys(t, m, "enter")
	if m.stage.mode != stageStash || len(m.stage.files) != 3 {
		t.Fatalf("stash preview: %+v", m.stage)
	}
	assertContains(t, ansi.Strip(m.View()), "Stash Preview", item.Ref, "[Space] Apply", "[g] Apply & Del")
	keys(t, m, "g")
	if len(m.data.stashes) != 0 || !m.data.dirty {
		t.Fatalf("pop: stashes=%+v dirty=%v", m.data.stashes, m.data.dirty)
	}
}

func TestTUICommitCheckoutOffersBranches(t *testing.T) {
	w, m := appFixture(t, "beta")
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.clean, "topic", "HEAD", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, "topic.txt", "topic change\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"topic.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Topic tip commit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Branch.Switch(t.Context(), w.clean, "main"); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")

	// Focus the commit graph (already on All Commits) and select the topic tip commit.
	keys(t, m, "3")
	topicIdx := slices.IndexFunc(m.stage.commits, func(c model.CommitItem) bool { return c.Subject == "Topic tip commit" })
	if topicIdx < 0 {
		t.Fatalf("missing Topic tip commit in %+v", m.stage.commits)
	}
	m.stage.cursor = topicIdx

	// Pressing Space on a branch-tip commit opens Checkout Branch with topic pre-selected.
	keys(t, m, "space")
	if m.dialog == nil || m.dialog.kind != "checkout-commit" || len(m.dialog.branches) != 1 || m.dialog.branches[0].Name != "topic" {
		t.Fatalf("expected checkout-commit dialog with topic, got %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Checkout Branch", "topic  (branch)", "Detached HEAD")

	// Confirming switches to branch topic instead of detached HEAD.
	keys(t, m, "enter")
	if m.data.branch != "topic" || m.dialog != nil {
		t.Fatalf("expected clean switch to topic, branch=%q dialog=%+v", m.data.branch, m.dialog)
	}

	// Pressing Space on current-only HEAD commit reports already on branch instead of detaching.
	topicIdx = slices.IndexFunc(m.stage.commits, func(c model.CommitItem) bool { return c.Subject == "Topic tip commit" })
	m.stage.cursor = topicIdx
	keys(t, m, "space")
	if m.dialog != nil {
		t.Fatalf("expected no dialog on current-only branch tip, got %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Already on 'topic'")

	// Pressing Space on a commit with no branch ref opens detached Checkout Commit dialog.
	writeFile(t, w.clean, "topic2.txt", "second topic change\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"topic2.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Second topic commit"}); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R", "3")
	plainIdx := slices.IndexFunc(m.stage.commits, func(c model.CommitItem) bool { return c.Subject == "Topic tip commit" })
	if plainIdx < 0 {
		t.Fatalf("missing plain ancestor commit in %+v", m.stage.commits)
	}
	m.stage.cursor = plainIdx
	keys(t, m, "space")
	if m.dialog == nil || m.dialog.title != "Checkout Commit" {
		t.Fatalf("expected detached Checkout Commit dialog on non-branch commit, got %+v", m.dialog)
	}
}

func TestTUILocalChangesHunksCommitAmendAndStash(t *testing.T) {
	w, m := appFixture(t, "alpha")
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter")
	selectFile(t, m, "baseline.go", false)
	if !slices.ContainsFunc(m.stage.lines, func(l model.DiffLine) bool { return len(l.Tokens) > 0 }) {
		t.Fatal("diff was not highlighted")
	}
	keys(t, m, "tab", "space")
	if !slices.ContainsFunc(m.data.changes, func(f model.FileChange) bool { return f.Path == "baseline.go" && f.Staged }) {
		t.Fatalf("hunk staging: %+v", m.data.changes)
	}
	keys(t, m, "tab")
	selectFile(t, m, "baseline.go", true)
	keys(t, m, "space")
	if m.active.repo.StagedCount != 1 {
		t.Fatalf("file unstage: %+v", m.data.changes)
	}
	selectFile(t, m, "baseline.go", false)
	keys(t, m, "space")
	if m.active.repo.StagedCount != 2 {
		t.Fatalf("file stage: %+v", m.data.changes)
	}
	keys(t, m, "c", "Commit staged files", "enter")
	assertContains(t, strings.Join(m.dialog.results, "\n"), "Committed")
	keys(t, m, "esc", "c", "tab", "tab", "space", "tab")
	if !m.dialog.checked(0) || m.dialog.fields[0].value != "Commit staged files" {
		t.Fatalf("amend did not preload the HEAD message: %+v", m.dialog)
	}
	keys(t, m, "ctrl+u", "Amended subject", "enter", "esc")
	detail, err := w.svc.History.GetCommitDetail(t.Context(), w.dirty, "HEAD")
	if err != nil || detail.Subject != "Amended subject" {
		t.Fatalf("amend: %+v %v", detail, err)
	}
	keys(t, m, "s", "tab", "stash untracked", "enter", "esc")
	if len(m.data.stashes) != 1 || m.data.dirty {
		t.Fatalf("save stash: %+v", m.data)
	}
}

func TestTUIDiffLargeAndStaleRepoLoad(t *testing.T) {
	w := newTestWorkspace(t)
	w.cfg.Diff.MaxFileBytes = 16
	svc := groveapp.NewServices(w.cfg, nil)
	t.Cleanup(svc.Close)
	m := newApp(t.Context(), w.cfg, svc, nil, "alpha")
	drain(t, m, m.Init())
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter")
	selectFile(t, m, "baseline.go", false)
	keys(t, m, "tab")
	assertContains(t, ansi.Strip(m.View()), "Diff collapsed", "Enter to load")
	cmd := special(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("Enter did not force load the diff")
	}
	keys(t, m, "1", "g", "g", "enter")
	drain(t, m, cmd)
	if m.active.target() != w.clean || m.stage.patch.Path == "baseline.go" && m.stage.mode == stageChanges {
		t.Fatalf("stale patch entered a different repo: %q %+v", m.active.target(), m.stage.patch)
	}
	keys(t, m, "1", "0")
	if m.current().target() != w.dirty {
		keys(t, m, "<", "j")
	}
	keys(t, m, "enter")
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter")
	selectFile(t, m, "baseline.go", false)
	keys(t, m, "tab", "enter")
	if m.stage.patch.TooLarge || len(m.stage.lines) == 0 {
		t.Fatalf("force load: %+v", m.stage.patch)
	}
}

func TestTUIWorktreeCreateAndGuardedRemove(t *testing.T) {
	w, m := appFixture(t, "alpha")
	keys(t, m, "w", "c", "feature/create", "enter")
	assertContains(t, ansi.Strip(m.View()), "Created worktree")
	keys(t, m, "esc", "esc")
	if len(m.active.repo.Worktrees) != 2 {
		t.Fatal("worktree creation did not refresh workspace")
	}
	linked := m.active.repo.Worktrees[1]
	writeFile(t, linked.Path, "local.txt", "uncommitted\n")
	keys(t, m, "w", "j", "D", "enter")
	if m.dialog.kind != "remove-tree" || !errors.Is(m.dialog.err, worktree.ErrWorktreeDirty) {
		t.Fatalf("dirty worktree guard: %+v", m.dialog)
	}
	keys(t, m, "F", "enter")
	if _, err := os.Stat(linked.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
	if len(m.active.repo.Worktrees) != 1 {
		t.Fatal("worktree removal did not refresh workspace")
	}
	if _, err := os.Stat(filepath.Join(w.dirty, "baseline.go")); err != nil {
		t.Fatal(err)
	}
}

func TestTUIGitFlowLFSAndHealth(t *testing.T) {
	w, m := appFixture(t, "beta")
	keys(t, m, "G", "enter", "esc", "G")
	assertContains(t, ansi.Strip(m.View()), "Start Feature", "Prod: main", "Dev: develop")
	keys(t, m, "enter", "login", "enter", "esc", "esc")
	if m.data.branch != "feature/login" || !m.data.flow.Initialized {
		t.Fatalf("flow start: %+v", m.data)
	}
	keys(t, m, "G", "enter", "enter", "esc", "esc")
	if m.data.branch != "develop" {
		t.Fatalf("flow finish: %+v", m.data)
	}

	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 5120\n"
	writeFile(t, w.clean, "asset.dat", pointer)
	keys(t, m, "R")
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter")
	assertContains(t, ansi.Strip(m.View()), "Git LFS Pointer", "5.0 KB", "○ Pointer only")
	keys(t, m, "tab", "w")
	assertContains(t, ansi.Strip(m.View()), "version https://git-lfs.github")
	keys(t, m, "L")
	assertContains(t, ansi.Strip(m.View()), "Git LFS")
	if m.dialog.locks || m.dialog.lfsLocks != nil {
		t.Fatal("locks loaded eagerly")
	}
	if m.dialog.lfs.Installed {
		assertContains(t, ansi.Strip(m.View()), "Initialize Git LFS locally")
		keys(t, m, "i", "esc", "L")
		if !m.dialog.lfs.Enabled {
			t.Fatalf("LFS install: %+v", m.dialog)
		}
		keys(t, m, "t", "*.png", "enter", "esc")
		assertContains(t, ansi.Strip(m.View()), "*.png")
		keys(t, m, "tab")
		if !m.dialog.locks {
			t.Fatal("Locks tab did not open")
		}
	} else {
		assertContains(t, ansi.Strip(m.View()), "git-lfs not found")
	}
	keys(t, m, "esc", "H")
	if m.dialog.report.Status != model.HealthWarn {
		t.Fatalf("health: %+v", m.dialog.report)
	}
	assertContains(t, ansi.Strip(m.View()), "Health", ".git/objects", "protected")
	keys(t, m, ">", "space", "enter")
	assertContains(t, strings.Join(m.dialog.results, "\n"), "Dry run")
}

func TestTUIConflictAbortAndRefActions(t *testing.T) {
	w, m := appFixture(t, "beta")
	keys(t, m, "3", "n", "topic", "enter", "esc")
	if m.data.branch != "topic" {
		t.Fatalf("branch creation checked out %q", m.data.branch)
	}
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Topic = 1\n")
	keys(t, m, "R")
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter", "a", "c", "Topic commit", "enter", "esc")
	topic := m.data.head
	chooseRef(t, m, "branch", "main")
	keys(t, m, "space")
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Main = 1\n")
	keys(t, m, "3", "R")
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter", "a", "c", "Main commit", "enter", "esc")
	mainHead := m.data.head

	chooseRef(t, m, "branch", "topic")
	keys(t, m, "M", "enter")
	if !m.data.op.InProgress || !m.data.op.HasConflicts || m.data.op.Kind != model.OpMerge {
		t.Fatalf("merge operation: %+v", m.data.op)
	}
	assertContains(t, ansi.Strip(m.View()), "MERGE CONFLICT", "A abort")
	keys(t, m, "esc", "A", "enter", "esc")
	if m.data.op.InProgress || m.data.head != mainHead {
		t.Fatalf("abort: %+v", m.data)
	}

	chooseRef(t, m, "branch", "topic")
	keys(t, m, "enter")
	if m.selectedCommit().Hash != topic || m.data.branch != "main" {
		t.Fatal("enter did not jump to ref without checkout")
	}
	keys(t, m, "T", "v10", "tab", "Release tag", "enter", "esc")
	chooseRef(t, m, "tag", "v10")
	keys(t, m, "enter")
	if m.selectedCommit().Hash != topic {
		t.Fatal("annotated tag did not resolve to its commit")
	}
	keys(t, m, "p")
	assertContains(t, ansi.Strip(m.View()), "Fast-Forward Only", "Rebase", "Pull (Merge)", "Fast-Forward to Upstream")
	keys(t, m, "esc")
	chooseRef(t, m, "branch", "topic")
	keys(t, m, "d", "enter")
	if m.dialog.kind != "delete-branch" || !errors.Is(m.dialog.err, branch.ErrBranchNotMerged) || m.dialog.checked(0) {
		t.Fatalf("unmerged branch guard: %+v", m.dialog)
	}
	keys(t, m, "F", "enter", "esc")
	if slices.ContainsFunc(m.data.branches, func(b model.BranchInfo) bool { return b.Name == "topic" }) {
		t.Fatal("topic survived explicit force deletion")
	}
}

func TestTUIConflictResolveSkipAndAutostash(t *testing.T) {
	w, m := appFixture(t, "beta")
	// 1. Stash apply conflict: !InProgress && HasConflicts.
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Stash = 1\n")
	if _, err := w.svc.Stash.Save(t.Context(), w.clean, stash.SaveOptions{Message: "stash change"}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Main = 1\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Main change"}); err != nil {
		t.Fatal(err)
	}
	// Trigger stash apply conflict; ignore error since Git exits non-zero on conflict.
	_ = w.svc.Stash.Apply(t.Context(), w.clean, "stash@{0}")
	// Start on commits view, then reload to verify auto-switch to changes & banner.
	drain(t, m, m.showStage(stageCommits))
	keys(t, m, "R")
	if m.data.op.InProgress || !m.data.op.HasConflicts {
		t.Fatalf("expected non-in-progress conflict, got %+v", m.data.op)
	}
	if m.stage.mode != stageChanges {
		t.Fatalf("expected auto-switch to stageChanges, got %v", m.stage.mode)
	}
	if m.localOps[w.clean] != model.OpConflict {
		t.Fatalf("localOps[%q] = %q, want %q", w.clean, m.localOps[w.clean], model.OpConflict)
	}
	view := ansi.Strip(m.View())
	assertContains(t, view, "UNRESOLVED CONFLICTS", "[m] Ours", "[t] Theirs", "Space resolve", "UU", "2-Way", "Summary")
	assertContains(t, ansi.Strip(m.conflictBanner(100)), "[Space] Resolve")
	if strings.Contains(view, "[C] Continue") || strings.Contains(view, "[A] Abort") {
		t.Fatalf("non-in-progress conflict banner should not show Continue/Abort: %s", view)
	}
	if strings.Contains(view, "[Space] Stage Hunk") {
		t.Fatalf("conflicted diff should not show Stage Hunk hint: %s", view)
	}
	if strings.Contains(view, "<<<<<<<") || strings.Contains(view, "3-Way") {
		t.Fatalf("2-way conflict view must not show raw conflict markers or 3-Way: %s", view)
	}
	// Toggle 2-Way <-> Summary with 'v'.
	keys(t, m, "v")
	if !m.stage.conflictSummary {
		t.Fatalf("expected 'v' to toggle conflict summary mode")
	}
	keys(t, m, "v")
	if m.stage.conflictSummary {
		t.Fatalf("expected second 'v' to return to 2-Way mode")
	}
	// Marker Guard: 'Space' while markers remain opens confirmation dialog instead of silently staging.
	keys(t, m, "3", "space")
	if m.dialog == nil || m.dialog.kind != "confirm" || !strings.Contains(m.dialog.title, "marker") {
		t.Fatalf("expected Marker Guard confirmation dialog on Space, got %+v", m.dialog)
	}
	keys(t, m, "esc")
	if !m.data.op.HasConflicts {
		t.Fatalf("cancelling Marker Guard dialog should leave conflict unresolved")
	}
	// Resolve via 't' (Accept Theirs) -> opens confirmation dialog, Enter confirms, Esc closes result.
	keys(t, m, "t")
	if m.dialog == nil || m.dialog.kind != "confirm" || !strings.Contains(m.dialog.title, "Theirs") {
		t.Fatalf("expected confirmation dialog for 't' (Use Theirs), got %+v", m.dialog)
	}
	keys(t, m, "enter", "esc")
	if m.data.op.HasConflicts {
		t.Fatalf("expected conflict resolved after confirming 't', got %+v", m.data.op)
	}
	if got := m.localOps[w.clean]; got != "" {
		t.Fatalf("expected localOps cleared after resolve, got %q", got)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Resolved stash"}); err != nil {
		t.Fatal(err)
	}

	// 2. Rebase conflict -> Skip via 'K' requires confirmation showing commit context.
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.clean, "topic", "", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst TopicRebase = 1\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Topic rebase commit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Branch.Switch(t.Context(), w.clean, "main"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst MainAhead = 1\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Main ahead"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Branch.Switch(t.Context(), w.clean, "topic"); err != nil {
		t.Fatal(err)
	}
	_, _ = w.svc.Branch.Rebase(t.Context(), w.clean, "main")
	keys(t, m, "R")
	if !m.data.op.InProgress || !m.data.op.HasConflicts || m.data.op.Kind != model.OpRebase {
		t.Fatalf("expected rebase conflict, got %+v", m.data.op)
	}
	assertContains(t, ansi.Strip(m.View()), "REBASE CONFLICT", "[K] Skip")
	// Verify AU/DU absence prompts map absent side to Delete confirmation.
	title, desc, destructive, skip := m.conflictActionPrompt(model.FileChange{Path: "gone.go", Status: "U", ConflictCode: "AU"}, model.ConflictTheirs)
	if skip || !destructive || !strings.Contains(title, "Delete gone.go") || !strings.Contains(desc, "Delete gone.go") {
		t.Fatalf("expected destructive delete prompt for AU Theirs, got title=%q desc=%q destructive=%v skip=%v", title, desc, destructive, skip)
	}
	// 'C' is blocked while conflicts remain.
	keys(t, m, "C")
	if !m.data.op.InProgress || !m.data.op.HasConflicts {
		t.Fatalf("expected 'C' blocked while conflicts remain, got %+v", m.data.op)
	}
	// 'K' opens Skip Commit confirmation dialog; Enter confirms and completes rebase.
	keys(t, m, "K")
	if m.dialog == nil || m.dialog.kind != "confirm" || m.dialog.title != "Skip Commit" {
		t.Fatalf("expected Skip Commit confirm dialog on 'K', got %+v", m.dialog)
	}
	keys(t, m, "enter", "esc")
	if m.data.op.InProgress || m.data.op.HasConflicts {
		t.Fatalf("expected rebase completed after confirming 'K' skip, got %+v", m.data.op)
	}
}

func TestTUICommitPagination(t *testing.T) {
	w := newTestWorkspace(t)
	for i := range commitPage {
		writeFile(t, w.clean, "count.txt", strconv.Itoa(i)+"\n")
		if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"count.txt"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Count " + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	m := newApp(t.Context(), w.cfg, w.svc, w.bus, "beta")
	drain(t, m, m.Init())
	if len(m.stage.commits) != commitPage || !m.stage.more || m.selectedCommit().Subject != "Count 199" {
		t.Fatalf("initial graph page: %d more=%v HEAD=%q", len(m.stage.commits), m.stage.more, m.selectedCommit().Subject)
	}
	keys(t, m, "3", ">", ">")
	if len(m.stage.commits) != commitPage+1 || m.stage.more || m.selectedCommit().Subject != "Initial commit" {
		t.Fatalf("second graph page: %d more=%v selected=%q", len(m.stage.commits), m.stage.more, m.selectedCommit().Subject)
	}
}

func TestCompactCommitInspectorShowsDiffCode(t *testing.T) {
	w, m := appFixture(t, "beta")
	paths := []string{"baseline.go"}
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst visibleAt24Rows = true\n")
	for i := range 5 {
		name := "extra-" + strconv.Itoa(i) + ".txt"
		writeFile(t, w.clean, name, "test\n")
		paths = append(paths, name)
	}
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, paths); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Six file changes"}); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	keys(t, m, "3", "R")
	view := m.View()
	assertViewSize(t, view, 80, 24)
	plain := ansi.Strip(view)
	_, diffBody, found := strings.Cut(plain, "@@ -")
	if !found || !strings.Contains(diffBody, "+ const visibleAt24Rows = true") {
		t.Fatalf("no added code rendered beneath the hunk header:\n%s", plain)
	}
}

func TestHelpShortcutsFitAtWideAndNarrowSizes(t *testing.T) {
	hints := []string{"W Multi-WT", "y Copy SHA", "Esc Clear", "c Commit", "` Tree/flat", "Enter Load", "O MR"}
	for _, size := range []tea.WindowSizeMsg{{Width: 140, Height: 38}, {Width: 80, Height: 24}} {
		t.Run(strconv.Itoa(size.Width), func(t *testing.T) {
			m := &app{width: size.Width, height: size.Height, styles: NewStyles()}
			keys(t, m, "?")
			var shown strings.Builder
			for cursor := 0; cursor < len(helpRows(helpWidth(m.width)-6)); cursor++ {
				view := m.View()
				assertViewSize(t, view, size.Width, size.Height)
				plain := ansi.Strip(view)
				if strings.Contains(plain, "…") {
					t.Fatalf("clipped shortcut text:\n%s", plain)
				}
				shown.WriteString(plain)
				if size.Width == 140 {
					break
				}
				keys(t, m, "j")
			}
			assertContains(t, shown.String(), hints...)
		})
	}
}

func TestMediumRailTogglesAndFocusRestores(t *testing.T) {
	m := &app{width: 120, height: 36, styles: NewStyles(), focus: paneWorkspaces}
	railHeader := "[1] Repos │ [2] Refs"
	visible := func(want bool) {
		t.Helper()
		view := m.View()
		assertViewSize(t, view, 120, 36)
		if strings.Contains(ansi.Strip(view), railHeader) != want {
			t.Fatalf("rail visible want %t after focus %v: %q", want, m.focus, ansi.Strip(view))
		}
	}
	visible(true)
	keys(t, m, "[")
	visible(false)
	if m.focus != paneStage {
		t.Fatalf("hiding the focused rail left focus at %v", m.focus)
	}
	keys(t, m, "[")
	visible(true)
	keys(t, m, "]")
	if m.rail != paneRefs || m.focus != paneStage {
		t.Fatalf("switching rail disturbed stage focus: rail=%v focus=%v", m.rail, m.focus)
	}
	visible(true)
	keys(t, m, "]")
	visible(false)
	keys(t, m, "2")
	visible(true)
	if m.focus != paneRefs {
		t.Fatalf("direct focus failed to reopen Refs: %v", m.focus)
	}
}

func TestOpenMRURLResolvesLaunchersOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake shell launcher requires POSIX sh")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "launcher.log")
	t.Setenv("PATH", dir)
	t.Setenv("GROVE_TEST_MR_LOG", record)
	const url = "https://example.invalid/compare/main...topic?expand=1&pr=1"
	if err := openMRURL(t.Context(), url); err == nil || !strings.Contains(err.Error(), "xdg-open") {
		t.Fatalf("missing launcher returned %v", err)
	}
	launchers := []string{"xdg-open"}
	if runtime.GOOS == "darwin" {
		launchers = []string{"xdg-open", "open"}
	}
	for _, launcher := range launchers {
		script := "#!/bin/sh\nprintf '%s %s' \"${0##*/}\" \"$1\" > \"$GROVE_TEST_MR_LOG\"\n"
		if err := os.WriteFile(filepath.Join(dir, launcher), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := openMRURL(t.Context(), url); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		if want := launcher + " " + url; string(got) != want {
			t.Errorf("launcher got %q, want %q", got, want)
		}
	}
}

func TestTUILazygitAlignedDefaults(t *testing.T) {
	w, m := appFixture(t, "alpha")
	// Commits: Enter views files, Space skips detached checkout on current-only HEAD, g opens Reset, t opens Revert.
	keys(t, m, "3", "enter")
	if m.stage.focus != stageFiles {
		t.Fatalf("Enter in graph focused %v, want stageFiles", m.stage.focus)
	}
	keys(t, m, "tab", "tab", "space")
	if m.dialog != nil {
		t.Fatalf("Space on current-only HEAD dialog = %+v, want nil", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Already on 'main'")
	keys(t, m, "g")
	if m.dialog == nil || m.dialog.kind != "reset" {
		t.Fatalf("g in graph dialog = %+v", m.dialog)
	}
	keys(t, m, "esc", "t")
	if m.dialog == nil || m.dialog.title != "Revert Commit" {
		t.Fatalf("t in graph dialog = %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Revert can be done without conflicts")
	keys(t, m, "esc")

	// Local Changes: a toggles stage/unstage all, A opens prefilled Amend, ` toggles tree/flat.
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter", "a")
	if _, unstaged := m.stage.filesUnder("", false); unstaged != 0 {
		t.Fatalf("first a left %d unstaged files", unstaged)
	}
	keys(t, m, "a")
	if _, staged := m.stage.filesUnder("", true); staged != 0 {
		t.Fatalf("second a left %d staged files", staged)
	}
	keys(t, m, "`")
	if !m.stage.flat {
		t.Fatal("backtick did not toggle flat file list")
	}
	keys(t, m, "A")
	if m.dialog == nil || m.dialog.kind != "commit" || !m.dialog.checked(0) || m.dialog.value(0) != "Initial commit" {
		t.Fatalf("A did not open preloaded amend dialog: %+v", m.dialog)
	}
	keys(t, m, "esc")

	// Refs: R renames local branch, r opens Rebase; Ctrl+R rescans workspaces.
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.dirty, "side", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	chooseRef(t, m, "branch", "side")
	keys(t, m, "R")
	if m.dialog == nil || m.dialog.title != "Rename Branch" {
		t.Fatalf("R in refs dialog = %+v", m.dialog)
	}
	keys(t, m, "esc", "r")
	if m.dialog == nil || m.dialog.title != "Rebase Branch" {
		t.Fatalf("r in refs dialog = %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Already up to date")
	keys(t, m, "esc", "M")
	if m.dialog == nil || m.dialog.title != "Merge Branch" {
		t.Fatalf("M in refs dialog = %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Already up to date")
	keys(t, m, "esc", "ctrl+r")
	if len(m.repos) == 0 {
		t.Fatal("Ctrl+R rescan left no repositories")
	}
}

func runBatchConcurrent(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	msgs := make([]tea.Msg, len(batch))
	var wg sync.WaitGroup
	for i, c := range batch {
		if c == nil {
			continue
		}
		wg.Go(func() { msgs[i] = c() })
	}
	wg.Wait()
	return msgs
}

func TestTUIParallelLoadRepoAndDecoupledTags(t *testing.T) {
	w := newTestWorkspace(t)

	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.dirty, "topic", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"v1.0", "v2.0"} {
		if _, err := w.svc.Branch.CreateTag(t.Context(), w.dirty, tag, "HEAD", ""); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, w.dirty, "stashed.txt", "stash me\n")
	if _, err := w.svc.Stash.Save(t.Context(), w.dirty, stash.SaveOptions{Message: "wip stash", IncludeUntracked: true, Paths: []string{"stashed.txt"}}); err != nil {
		t.Fatal(err)
	}

	m := newApp(t.Context(), w.cfg, w.svc, w.bus, "alpha")
	m.toastTimer = nil
	scan := m.Init()()
	// Stop before draining loadRepo so we can drive repoCmd and tagsCmd independently.
	m.Update(scan)
	m.repoCache.Clear()
	m.data = repoData{}

	batch, ok := m.loadRepo()().(tea.BatchMsg)
	if !ok || len(batch) != 3 {
		t.Fatalf("loadRepo batch len = %d, want 3 (repo, tags, graph)", len(batch))
	}

	// 1. repoCmd lands before tagsCmd: branches, stashes, and changes paint immediately.
	rMsg, ok := batch[0]().(repoMsg)
	if !ok {
		t.Fatalf("first batch cmd returned %T, want repoMsg", rMsg)
	}
	m.Update(rMsg)
	if m.data.err != nil || m.data.changeErr != nil {
		t.Fatalf("repoMsg errors: err=%v changeErr=%v", m.data.err, m.data.changeErr)
	}
	if !slices.ContainsFunc(m.data.branches, func(b model.BranchInfo) bool { return b.Name == "topic" }) {
		t.Fatalf("branches missing topic: %+v", m.data.branches)
	}
	if len(m.data.stashes) != 1 || len(m.data.changes) == 0 || !m.data.dirty {
		t.Fatalf("repo data incomplete before tags: stashes=%d changes=%d dirty=%v", len(m.data.stashes), len(m.data.changes), m.data.dirty)
	}
	if len(m.data.tags) != 0 {
		t.Fatalf("tags unexpectedly populated before tagsCmd: %+v", m.data.tags)
	}

	// Position ref cursor on the stash row (below Tags) and apply tagsMsg.
	stashIdx := slices.IndexFunc(m.refRows(), func(r refRow) bool { return r.kind == "stash" })
	if stashIdx < 0 {
		t.Fatal("stash row missing before tags arrived")
	}
	m.refIndex = stashIdx

	tMsg, ok := batch[1]().(tagsMsg)
	if !ok {
		t.Fatalf("second batch cmd returned %T, want tagsMsg", tMsg)
	}
	m.Update(tMsg)
	if len(m.data.tags) != 2 {
		t.Fatalf("tags = %+v, want 2 tags", m.data.tags)
	}
	rows := m.refRows()
	if m.refIndex >= len(rows) || rows[m.refIndex].kind != "stash" {
		t.Fatalf("refIndex drifted after tagsMsg: index=%d row=%+v", m.refIndex, rows[min(m.refIndex, len(rows)-1)])
	}

	// 2. Reverse arrival order: tagsMsg arrives before repoMsg for the same generation.
	m.repoCache.Clear()
	m.data = repoData{}
	batch2 := m.loadRepo()().(tea.BatchMsg)
	m.Update(batch2[1]())
	if len(m.data.tags) != 2 {
		t.Fatalf("tags before repoMsg = %+v, want 2", m.data.tags)
	}
	m.Update(batch2[0]())
	if len(m.data.tags) != 2 {
		t.Fatalf("repoMsg clobbered earlier tagsMsg: %+v", m.data.tags)
	}
	if cached, ok := m.repoCache.Get(w.dirty, ""); !ok || len(cached.Tags) != 2 || len(cached.Branches) < 2 {
		t.Fatalf("repoCache missing combined repo+tags data: ok=%v cached=%+v", ok, cached)
	}

	// 3. Stale tagsMsg generations are dropped cleanly without mutating data, cache, or errors.
	staleID := m.repoLoad.id
	_ = m.loadRepo()
	m.lastErr = nil
	m.Update(tagsMsg{id: staleID, path: w.dirty, tags: []model.TagInfo{{Name: "stale-tag"}}})
	m.Update(tagsMsg{id: staleID, path: w.dirty, err: errors.New("stale tag error")})
	if slices.ContainsFunc(m.data.tags, func(tg model.TagInfo) bool { return tg.Name == "stale-tag" }) {
		t.Fatalf("stale tagsMsg mutated m.data.tags: %+v", m.data.tags)
	}
	if m.lastErr != nil {
		t.Fatalf("stale tagsMsg error surfaced: %+v", m.lastErr)
	}
}

func TestServicesCloseAndWithConfigRunnerCleanup(t *testing.T) {
	// Nil and zero-value Services.Close are nil-safe.
	(*groveapp.Services)(nil).Close()
	(&groveapp.Services{}).Close()

	w, m := appFixture(t, "alpha")
	t.Cleanup(func() { m.svc.Close() })
	m.configPath = w.configPath

	oldSvc := m.svc
	oldBranch := m.svc.Branch
	oldHL := m.svc.Highlighter
	if oldBranch == nil || oldHL == nil {
		t.Fatal("NewServices did not initialize core services")
	}

	next := m.cfg.Clone()
	next.ScanConcurrency = max(2, next.ScanConcurrency+1)
	drain(t, m, m.saveConfig(next, "Updated"))
	if m.svc == nil || m.svc == oldSvc || m.svc.Branch == oldBranch {
		t.Fatal("saveConfig did not replace services with a new runner on concurrency change")
	}
	if m.svc.Highlighter != oldHL {
		t.Fatal("saveConfig did not reuse syntax highlighter")
	}
	if branches, err := m.svc.Branch.ListBranches(t.Context(), w.dirty); err != nil || len(branches) == 0 {
		t.Fatalf("new services failed after old runner closed: branches=%+v err=%v", branches, err)
	}
	fake := &blockingRepoSetter{started: make(chan struct{}), release: make(chan struct{})}
	m.setWatcher(fake)
	m.quit()
	if !fake.closed {
		t.Fatal("quit() did not close watcher coordinator")
	}
	m.svc.Close()
	m.svc.Close()
}

type blockingRepoSetter struct {
	mu      sync.Mutex
	calls   [][]model.RepoSummary
	closed  bool
	started chan struct{}
	release chan struct{}
}

func (b *blockingRepoSetter) SetRepos(repos []model.RepoSummary) {
	b.mu.Lock()
	first := len(b.calls) == 0
	b.calls = append(b.calls, slices.Clone(repos))
	b.mu.Unlock()
	if first {
		close(b.started)
		<-b.release
	}
}

func (b *blockingRepoSetter) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
}

func TestTUIWatcherAsyncAndEchoSuppression(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })

	// Perform a real TUI write (stage baseline.go) and verify 450ms echo suppression on w.dirty.
	chooseRef(t, m, "changes", "Local Changes")
	keys(t, m, "enter")
	selectFile(t, m, "baseline.go", false)
	keys(t, m, "space")

	if !m.watchCoord.IsSuppressed(w.dirty) {
		t.Fatal("write did not arm watcher echo suppression")
	}
	if _, cmd := m.Update(watcherRepoMsg{path: w.dirty}); cmd != nil {
		t.Fatal("watcher echo within 450ms window was not suppressed")
	}
	// Unrelated repos are not suppressed.
	_, cleanCmd := m.Update(watcherRepoMsg{path: w.clean})
	if cleanCmd == nil {
		t.Fatal("unrelated repo was unexpectedly suppressed")
	}
	drain(t, m, cleanCmd)

	// Once the suppression window expires, watcher events refresh normally.
	m.watchCoord = groveapp.NewWatcherCoordinator(nil, 15*time.Millisecond)
	m.suppressWatcher(w.dirty)
	time.Sleep(25 * time.Millisecond)
	_, dirtyCmd := m.Update(watcherRepoMsg{path: w.dirty})
	if dirtyCmd == nil {
		t.Fatal("watcher did not resume after suppression window expired")
	}
	if m.watchCoord.IsSuppressed(w.dirty) {
		t.Fatal("expired suppression entry was not cleared")
	}
	drain(t, m, dirtyCmd)

	// Async watchRepos offloads SetRepos onto a coalescing background worker instead of blocking Update.
	fake := &blockingRepoSetter{started: make(chan struct{}), release: make(chan struct{})}
	m.setWatcher(fake)
	m.repos = []model.RepoSummary{{Path: w.dirty}}
	m.watchRepos()
	<-fake.started
	m.repos = []model.RepoSummary{{Path: w.dirty}, {Path: "/tmp/intermediate"}}
	m.watchRepos()
	m.repos = []model.RepoSummary{{Path: w.dirty}, {Path: w.clean}}
	m.watchRepos()
	close(fake.release)
	m.watchCoord.Flush()
	fake.mu.Lock()
	calls := len(fake.calls)
	var lastPaths []string
	if calls > 0 {
		for _, r := range fake.calls[calls-1] {
			lastPaths = append(lastPaths, r.Path)
		}
	}
	fake.mu.Unlock()
	if calls != 2 || !slices.Equal(lastPaths, []string{w.dirty, w.clean}) {
		t.Fatalf("watchRepos coalescing unexpected: calls=%d last=%v", calls, lastPaths)
	}

	// Real RepoWatcher closes cleanly via WatcherCoordinator.
	watcher, err := workspace.NewRepoWatcher(50*time.Millisecond, func(string) {})
	if err != nil {
		t.Fatalf("NewRepoWatcher: %v", err)
	}
	m.setWatcher(watcher)
	t.Cleanup(m.watchCoord.Close)
	m.watchRepos()
	m.watchCoord.Flush()
}

func TestTUIRepoCacheHydrationEvictionAndInvalidation(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })

	if _, err := w.svc.Branch.CreateTag(t.Context(), w.dirty, "v1.0", "HEAD", ""); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	if len(m.data.tags) != 1 || m.data.tags[0].Name != "v1.0" {
		t.Fatalf("expected v1.0 tag loaded: %+v", m.data.tags)
	}

	// Switch to w.clean and settle.
	cleanIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.tree == nil && r.repoPath() == w.clean })
	if cleanIdx < 0 {
		t.Fatal("clean repo row missing")
	}
	drain(t, m, m.activate(m.rows[cleanIdx], false))
	if m.active.target() != w.clean {
		t.Fatalf("active target = %q, want %q", m.active.target(), w.clean)
	}

	// Switch back to w.dirty WITHOUT draining the background refresh: m.data hydrates immediately!
	dirtyIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.tree == nil && r.repoPath() == w.dirty })
	if dirtyIdx < 0 {
		t.Fatal("dirty repo row missing")
	}
	refreshCmd := m.activate(m.rows[dirtyIdx], false)
	if refreshCmd == nil {
		t.Fatal("activate did not return background refresh command")
	}
	if m.data.branch != "main" || len(m.data.branches) == 0 || len(m.data.tags) != 1 || m.data.tags[0].Name != "v1.0" || len(m.data.changes) == 0 || !m.data.dirty {
		t.Fatalf("repoCache did not hydrate immediately on switch: %+v", m.data)
	}
	drain(t, m, refreshCmd)

	// Watcher refresh invalidates cached entry for that repo.
	if _, ok := m.repoCache.Get(w.clean, ""); !ok {
		t.Fatal("w.clean should be cached before watcher invalidation")
	}
	m.Update(watcherRefreshMsg{path: w.clean, loads: m.watchLoadsID, repo: model.RepoSummary{Path: w.clean, Name: "clean-repo", Group: "beta", Branch: "main"}})
	if _, ok := m.repoCache.Get(w.clean, ""); ok {
		t.Fatal("watcherRefreshMsg did not invalidate repoCache")
	}

	// Write action invalidates cached entry for the mutated repo (including linked worktrees).
	storeRepoSnapshot(&m.repoCache, w.dirty+"-wt", w.dirty, repoData{head: "abc", branch: "wt"})
	m.Update(actionMsg{repoPath: w.dirty, write: true})
	if _, ok := m.repoCache.Get(w.dirty, ""); ok {
		t.Fatal("actionMsg did not invalidate main worktree cache entry")
	}
	if _, ok := m.repoCache.Get(w.dirty+"-wt", ""); ok {
		t.Fatal("actionMsg did not invalidate linked worktree cache entry")
	}

	// Ctrl+R rescan clears entire repoCache.
	storeRepoSnapshot(&m.repoCache, w.dirty, w.dirty, repoData{head: "abc"})
	_ = special(m, tea.KeyCtrlR)
	if _, ok := m.repoCache.Get(w.dirty, ""); ok {
		t.Fatal("Ctrl+R rescan did not clear repoCache")
	}

	// Bounded 16-entry LRU eviction preserves recently accessed entry and evicts oldest.
	var cache groveapp.WorktreeCache
	for i := range groveapp.WorktreeCacheCapacity {
		key := fmt.Sprintf("/repo/%02d", i)
		storeRepoSnapshot(&cache, key, key, repoData{head: fmt.Sprintf("sha-%02d", i)})
	}
	if _, ok := cache.Get("/repo/00", ""); !ok {
		t.Fatal("expected /repo/00 in cache")
	}
	storeRepoSnapshot(&cache, "/repo/16", "/repo/16", repoData{head: "sha-16"})
	if cache.Len() != groveapp.WorktreeCacheCapacity {
		t.Fatalf("cache size = %d, want %d", cache.Len(), groveapp.WorktreeCacheCapacity)
	}
	if _, ok := cache.Get("/repo/01", ""); ok {
		t.Fatal("oldest LRU entry /repo/01 was not evicted")
	}
	if _, ok := cache.Get("/repo/00", ""); !ok {
		t.Fatal("recently accessed /repo/00 was unexpectedly evicted")
	}
	if _, ok := cache.Get("/repo/16", ""); !ok {
		t.Fatal("newly inserted /repo/16 missing")
	}
}

func BenchmarkTUILoadRepo(b *testing.B) {
	b.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	b.Setenv("GIT_AUTHOR_DATE", "2000-01-01T00:00:00Z")
	b.Setenv("GIT_COMMITTER_DATE", "2000-01-01T00:00:00Z")
	b.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	repo := filepath.Join(root, "bench", "repo")
	cfg := config.Default()
	cfg.Roots = []string{root}
	svc := groveapp.NewServices(cfg, nil)
	b.Cleanup(svc.Close)

	for _, dir := range []string{".git/objects", ".git/refs/heads"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
			b.Fatal(err)
		}
	}
	writeBenchFile := func(name, content string) {
		b.Helper()
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	writeBenchFile(".git/HEAD", "ref: refs/heads/main\n")
	writeBenchFile(".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove Bench\n\temail = bench@example.invalid\n")
	var head string
	for i := range 10 {
		writeBenchFile("file.go", fmt.Sprintf("package bench\n\nconst Version = %d\n", i))
		if err := svc.Diff.StageFiles(b.Context(), repo, []string{"file.go"}); err != nil {
			b.Fatal(err)
		}
		head, err = svc.Diff.Commit(b.Context(), repo, diff.CommitOptions{Message: fmt.Sprintf("Commit %d", i)})
		if err != nil {
			b.Fatal(err)
		}
	}

	// Create 15 branches and 100 tags in one fast update-ref --stdin call.
	var refs strings.Builder
	for i := range 15 {
		fmt.Fprintf(&refs, "create refs/heads/feature/branch-%02d %s\n", i, head)
	}
	for i := range 100 {
		fmt.Fprintf(&refs, "create refs/tags/v0.%d.0 %s\n", i, head)
	}
	seedRunner := gitexec.NewRunner(1)
	b.Cleanup(seedRunner.Close)
	if _, err := seedRunner.RunWithStdin(b.Context(), repo, []byte(refs.String()), "update-ref", "--stdin"); err != nil {
		b.Fatal(err)
	}

	for i := range 2 {
		name := fmt.Sprintf("stash-%d.txt", i)
		writeBenchFile(name, fmt.Sprintf("stash payload %d\n", i))
		if _, err := svc.Stash.Save(b.Context(), repo, stash.SaveOptions{
			Message:          fmt.Sprintf("bench stash %d", i),
			IncludeUntracked: true,
			Paths:            []string{name},
		}); err != nil {
			b.Fatal(err)
		}
	}

	writeBenchFile("file.go", "package bench\n\nconst Version = 999\n")
	writeBenchFile("staged.go", "package bench\n\nvar Staged = true\n")
	writeBenchFile("untracked.go", "package bench\n\nvar Untracked = true\n")
	if err := svc.Diff.StageFiles(b.Context(), repo, []string{"staged.go"}); err != nil {
		b.Fatal(err)
	}

	repos, err := svc.Workspace.ScanAll(b.Context())
	if err != nil || len(repos) != 1 {
		b.Fatalf("ScanAll: repos=%d err=%v", len(repos), err)
	}
	m := newApp(b.Context(), cfg, svc, nil, "")
	m.toastTimer = nil
	m.repos = repos
	m.rebuildRows()
	m.active = repoRow{group: repos[0].Group, repo: &m.repos[0]}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.repoCache.Clear()
		m.data = repoData{}
		for _, msg := range runBatchConcurrent(m.loadRepo()) {
			m.Update(msg)
		}
		if m.data.err != nil || m.data.changeErr != nil || len(m.data.branches) < 15 || len(m.data.tags) < 100 || len(m.data.stashes) < 2 || len(m.data.changes) < 3 {
			b.Fatalf("loadRepo incomplete: err=%v changeErr=%v branches=%d tags=%d stashes=%d changes=%d",
				m.data.err, m.data.changeErr, len(m.data.branches), len(m.data.tags), len(m.data.stashes), len(m.data.changes))
		}
	}
}

func TestTUIDeleteBranchWithRemote(t *testing.T) {
	w := newTestWorkspace(t)
	runner := gitexec.NewRunner(1)
	t.Cleanup(runner.Close)
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	remote := filepath.Join(t.TempDir(), "origin.git")
	run(w.clean, "init", "--bare", "--initial-branch=main", remote)
	run(w.clean, "remote", "add", "origin", remote)
	run(w.clean, "push", "-u", "origin", "main")
	run(w.clean, "switch", "-c", "feat/tui-remote")
	run(w.clean, "push", "-u", "origin", "feat/tui-remote")
	run(w.clean, "switch", "main")

	m := newApp(t.Context(), w.cfg, w.svc, w.bus, "beta")
	drain(t, m, m.Init())
	chooseRef(t, m, "branch", "feat/tui-remote")
	keys(t, m, "d")
	assertContains(t, ansi.Strip(m.View()), "Also delete origin/feat/tui-remote (R)")
	keys(t, m, "r", "enter", "esc")
	if slices.ContainsFunc(m.data.branches, func(b model.BranchInfo) bool { return b.Name == "feat/tui-remote" || b.Name == "origin/feat/tui-remote" }) {
		t.Fatalf("branch still listed after local+remote delete: %+v", m.data.branches)
	}
	if got := run(remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/tui-remote"); got != "" {
		t.Fatalf("remote branch survived TUI delete: %q", got)
	}
}

func TestTUIConflictGuardsFolderBusyDriftAndSearch(t *testing.T) {
	w, m := appFixture(t, "beta")
	runner := gitexec.NewRunner(1)
	t.Cleanup(runner.Close)
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), w.clean, args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(out)
	}

	// Build a folder pkg/ containing a UU conflicted file AND a normal modified file.
	writeFile(t, w.clean, "pkg/conf.go", "package pkg\n\nconst v = 0\nconst tail = 0\n")
	writeFile(t, w.clean, "pkg/normal.go", "package pkg\n\nconst ok = 1\n")
	git("add", "pkg/conf.go", "pkg/normal.go")
	git("commit", "-m", "add pkg files")
	git("checkout", "-b", "topic")
	writeFile(t, w.clean, "pkg/conf.go", "package pkg\n\nconst v = 1 // needle\nconst tail = 2 // needle\n")
	git("commit", "-am", "topic pkg")
	git("checkout", "main")
	writeFile(t, w.clean, "pkg/conf.go", "package pkg\n\nconst v = 9 // needle\nconst tail = 8 // needle\n")
	git("commit", "-am", "main pkg")
	_, _ = runner.Run(t.Context(), w.clean, "merge", "topic")
	writeFile(t, w.clean, "pkg/normal.go", "package pkg\n\nconst ok = 2\n")

	keys(t, m, "R")
	if !m.data.op.HasConflicts || m.stage.mode != stageChanges {
		t.Fatalf("expected merge conflict in stageChanges, op=%+v mode=%v", m.data.op, m.stage.mode)
	}

	// 1. P0 #3: Pressing Space on the folder row pkg MUST stage ONLY pkg/normal.go and leave pkg/conf.go conflicted!
	m.stage.flat = false
	m.stage.focus = stageFiles
	rows := m.stage.fileRows()
	folderIdx := slices.IndexFunc(rows, func(r stageFileRow) bool { return r.key != "" && r.label == "pkg" && !r.staged })
	if folderIdx < 0 {
		t.Fatalf("expected unstaged folder row pkg, got %+v", rows)
	}
	m.stage.fileCursor = folderIdx
	keys(t, m, "space")
	if !m.data.op.HasConflicts || !slices.Contains(m.data.op.ConflictFiles, "pkg/conf.go") {
		t.Fatalf("folder Space bypassed Marker Guard and staged conflicted pkg/conf.go! op=%+v", m.data.op)
	}
	if !slices.ContainsFunc(m.data.changes, func(c model.FileChange) bool { return c.Path == "pkg/normal.go" && c.Staged }) {
		t.Fatalf("expected pkg/normal.go to be staged, changes=%+v", m.data.changes)
	}

	// Select pkg/conf.go cleanly.
	rows = m.stage.fileRows()
	confIdx := slices.IndexFunc(rows, func(r stageFileRow) bool { return r.file >= 0 && m.stage.files[r.file].Path == "pkg/conf.go" })
	if confIdx < 0 {
		t.Fatalf("expected pkg/conf.go in file rows")
	}
	m.stage.fileCursor = confIdx
	drain(t, m, m.loadPatch(false))

	// 2. P1 #1: Diff search matches against rendered conflict lines and 'n' advances match index before region stepping!
	m.stage.focus = stageDiff
	m.stage.diffQuery = "needle"
	m.rebuildDiffMatches(true)
	if len(m.stage.diffMatches) < 2 {
		t.Fatalf("expected >= 2 diffMatches for 'needle' in conflict view, got %v", m.stage.diffMatches)
	}
	firstMatch := m.stage.diffMatch
	keys(t, m, "n")
	if m.stage.diffMatch == firstMatch {
		t.Fatalf("expected 'n' to advance search match index from %d, still %d", firstMatch, m.stage.diffMatch)
	}
	m.stage.diffQuery = ""
	m.rebuildDiffMatches(false)

	// 3. P0 #4: When patchBusy is true and patch is empty in stageDiff, Space MUST open confirmation (NOT direct resolve!).
	savedPatch := m.stage.patch
	m.stage.patchBusy = true
	m.stage.patch = model.FileDiff{}
	cmd := m.stageKey(" ")
	if cmd != nil {
		t.Fatalf("expected Space during patchBusy on conflicted file to open confirmation dialog (nil cmd), got non-nil cmd")
	}
	if m.dialog == nil || m.dialog.kind != "confirm" {
		t.Fatalf("expected confirmation dialog during patchBusy Space, got %+v", m.dialog)
	}
	m.dialog = nil
	m.stage.patchBusy = false
	m.stage.patch = savedPatch

	// 3b. Live Marker Re-Check on Direct Mark Resolved: preview sees WorkingMarkers == 0, then markers are
	// externally written back to disk without touching the index -> pressing Space MUST block with ZERO git add!
	writeFile(t, w.clean, "pkg/conf.go", "package pkg\n\nconst v = 42\n")
	drain(t, m, m.loadPatch(false))
	if m.stage.patch.Conflict == nil || m.stage.patch.Conflict.WorkingMarkers != 0 {
		t.Fatalf("expected clean WorkingMarkers == 0 in preview, got %+v", m.stage.patch.Conflict)
	}
	writeFile(t, w.clean, "pkg/conf.go", "package pkg\n<<<<<<< HEAD\nconst v = 9\n=======\nconst v = 1\n>>>>>>> topic\n")
	keys(t, m, "space")
	if !m.data.op.HasConflicts || !slices.Contains(m.data.op.ConflictFiles, "pkg/conf.go") {
		t.Fatalf("direct Mark Resolved staged conflict markers written after preview! op=%+v", m.data.op)
	}
	if m.lastErr == nil || !strings.Contains(m.lastErr.detail, "conflict markers detected") {
		t.Fatalf("expected conflict markers detected error in lastErr, got %+v", m.lastErr)
	}

	// 4. P0 #5: Open Use Theirs confirmation on UU file, externally mutate index to AU (stage 3 removed),
	// press Enter -> MUST fail with drift error and NOT delete pkg/conf.go!
	keys(t, m, "t")
	if m.dialog == nil || m.dialog.kind != "confirm" {
		t.Fatalf("expected Use Theirs confirmation dialog, got %+v", m.dialog)
	}
	// Replace index entry for pkg/conf.go with AU (only stage 2 present, stage 3 absent!).
	oursOID := git("rev-parse", ":2:pkg/conf.go")
	git("update-index", "--force-remove", "--", "pkg/conf.go")
	updateCmd := []byte(fmt.Sprintf("100644 %s 2\tpkg/conf.go\n", oursOID))
	if _, err := runner.RunWithStdin(t.Context(), w.clean, updateCmd, "update-index", "--index-info"); err != nil {
		t.Fatalf("update-index AU setup: %v", err)
	}
	keys(t, m, "enter")
	if _, err := os.Stat(filepath.Join(w.clean, "pkg/conf.go")); err != nil {
		t.Fatalf("stale TUI confirmation deleted pkg/conf.go after UU->AU drift: %v", err)
	}
	if m.dialog == nil || m.dialog.err == nil || !strings.Contains(m.dialog.err.Error(), "conflict state changed") {
		t.Fatalf("expected drift error on stale TUI confirmation, got dialog=%+v", m.dialog)
	}
}

func TestTUICreateTagRemembersPushOption(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })
	m.configPath = w.configPath

	// Seed an unrelated on-disk UI preference written externally so TUI submit must preserve it.
	diskCfg, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("load config.toml: %v", err)
	}
	diskCfg.UI.MergeStrategy = "no_ff"
	if err := config.Save(w.configPath, diskCfg); err != nil {
		t.Fatalf("save config.toml: %v", err)
	}

	_ = m.newTag("HEAD", "main")
	if m.dialog == nil || len(m.dialog.toggles) != 1 || m.dialog.toggles[0].checked {
		t.Fatalf("expected initial Create Tag push toggle unchecked, got %+v", m.dialog)
	}
	m.dialog.fields[0].value = "v0.1.0-tui"
	m.dialog.toggles[0].checked = true
	drain(t, m, m.dialog.submit(m.dialog))

	saved, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml after push=true: %v", err)
	}
	if !saved.UI.CreateTagPush || saved.UI.MergeStrategy != "no_ff" {
		t.Fatalf("after push=true submit, saved UI = %+v", saved.UI)
	}

	_ = m.newTag("HEAD", "main")
	if m.dialog == nil || !m.dialog.toggles[0].checked {
		t.Fatalf("reopened Create Tag did not restore CreateTagPush=true: %+v", m.dialog)
	}
	m.dialog.fields[0].value = "v0.1.1-tui"
	m.dialog.toggles[0].checked = false
	drain(t, m, m.dialog.submit(m.dialog))

	saved, err = config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml after push=false: %v", err)
	}
	if saved.UI.CreateTagPush || saved.UI.MergeStrategy != "no_ff" {
		t.Fatalf("after push=false submit, saved UI = %+v", saved.UI)
	}

	_ = m.newTag("HEAD", "main")
	if m.dialog == nil || m.dialog.toggles[0].checked {
		t.Fatalf("reopened Create Tag did not restore CreateTagPush=false: %+v", m.dialog)
	}
}

func TestTUIPushRemoteAheadDiagnosisAndRecovery(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })
	for i, r := range m.rows {
		if r.target() == w.clean {
			m.selected = i
			drain(t, m, m.activate(r, true))
			break
		}
	}
	if m.active.target() != w.clean {
		t.Fatalf("failed to activate w.clean, active=%q", m.active.target())
	}

	runner := gitexec.NewRunner(2)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
		return strings.TrimSpace(out)
	}

	tmp := t.TempDir()
	remote := filepath.Join(tmp, "origin.git")
	gitIn(tmp, "init", "--bare", remote)
	gitIn(w.clean, "remote", "add", "origin", remote)
	gitIn(w.clean, "push", "-u", "origin", "main")

	// Advance remote from another clone so local push is rejected.
	other := filepath.Join(tmp, "other")
	gitIn(tmp, "clone", "-b", "main", remote, other)
	gitIn(other, "config", "user.name", "Other")
	gitIn(other, "config", "user.email", "other@example.com")
	writeFile(t, other, "remote.txt", "ahead\n")
	gitIn(other, "add", "remote.txt")
	gitIn(other, "commit", "-m", "remote ahead")
	gitIn(other, "push", "origin", "main")

	// Create a local commit and refresh TUI state.
	writeFile(t, w.clean, "local.txt", "local\n")
	gitIn(w.clean, "add", "local.txt")
	gitIn(w.clean, "commit", "-m", "local commit")
	drain(t, m, m.loadRepo())

	// Push via TUI (`P` opens Push confirmation dialog, `enter` confirms): should classify remote ahead and auto-open the centered recovery dialog.
	keys(t, m, "P")
	if m.dialog == nil || m.dialog.kind != "push" {
		t.Fatalf("expected P to open push confirmation dialog, got %+v", m.dialog)
	}
	keys(t, m, "enter")
	if m.lastErr == nil || !strings.Contains(strings.ToLower(m.lastErr.summary), "remote has newer commits") ||
		!strings.Contains(strings.ToLower(m.lastErr.hint), "pull") ||
		len(m.lastErr.actions) < 3 || m.lastErr.actions[0].Kind != groveapp.ErrorActionPullRebase {
		t.Fatalf("expected push remote-ahead diagnosis with Pull actions, got %+v", m.lastErr)
	}
	if m.dialog == nil || m.dialog.kind != "error-details" {
		t.Fatalf("expected foreground push rejection to auto-open recovery dialog, got %+v", m.dialog)
	}
	if !strings.Contains(m.statusSlot(), "Fix/Details") {
		t.Fatalf("statusSlot should advertise Fix/Details, got %q", m.statusSlot())
	}

	// Pressing `2` or `1` only moves selection (no accidental immediate execution); `enter` runs selected action.
	keys(t, m, "2")
	if m.dialog == nil || m.lastErr == nil || m.lastErr.selected != 1 {
		t.Fatalf("pressing 2 should only select option 2 without executing, dialog=%+v lastErr=%+v", m.dialog, m.lastErr)
	}
	keys(t, m, "1", "enter")
	if m.lastErr != nil {
		t.Fatalf("recovery pull failed: %+v", m.lastErr)
	}
	keys(t, m, "P", "enter")
	if m.lastErr != nil {
		t.Fatalf("push after recovery pull failed: %+v", m.lastErr)
	}
	if got := gitIn(remote, "rev-parse", "refs/heads/main"); got != gitIn(w.clean, "rev-parse", "HEAD") {
		t.Fatalf("remote HEAD = %s, want local HEAD", got)
	}
}

func TestTUIStageOtherRepoWhilePushInFlight(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })

	runner := gitexec.NewRunner(2)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
		return strings.TrimSpace(out)
	}

	remote := filepath.Join(t.TempDir(), "origin.git")
	gitIn(w.clean, "init", "--bare", remote)
	gitIn(w.clean, "remote", "add", "origin", remote)
	gitIn(w.clean, "push", "-u", "origin", "main")
	writeFile(t, w.clean, "ahead.txt", "ahead\n")
	gitIn(w.clean, "add", "ahead.txt")
	gitIn(w.clean, "commit", "-m", "Ahead commit")

	// Activate w.clean and start push without running the returned tea.Cmd yet (push is in flight).
	for i, r := range m.rows {
		if r.target() == w.clean {
			m.selected = i
			drain(t, m, m.activate(r, true))
			break
		}
	}
	// Open Push dialog (`P`) and confirm (`enter`) without running the returned tea.Cmd yet (push is in flight).
	_ = press(m, "P")
	if m.dialog == nil || m.dialog.kind != "push" {
		t.Fatalf("expected P to open push dialog, got %+v", m.dialog)
	}
	pushCmd := special(m, tea.KeyEnter)
	if pushCmd == nil {
		t.Fatal("expected push command for w.clean")
	}
	if got := m.activeBusy(); got != "Pushing…" {
		t.Fatalf("expected activeBusy on w.clean to be Pushing…, got %q", got)
	}
	if dupCmd := press(m, "P"); dupCmd != nil {
		t.Fatal("expected duplicate push on same repo w.clean to stay blocked while push is in flight")
	}

	// Switch to w.dirty while w.clean push is still in flight, open Local Changes, and stage baseline.go.
	for i, r := range m.rows {
		if r.target() == w.dirty {
			m.selected = i
			drain(t, m, m.activate(r, true))
			break
		}
	}
	if got := m.activeBusy(); got != "" {
		t.Fatalf("expected w.dirty to be idle while only w.clean is pushing, got activeBusy=%q", got)
	}
	keys(t, m, "\\")
	selectFile(t, m, "baseline.go", false)
	stageCmd := special(m, tea.KeySpace)
	if stageCmd == nil {
		t.Fatalf("expected staging baseline.go in w.dirty to run while w.clean push is in flight (busy=%q activeBusy=%q)", m.busy, m.activeBusy())
	}
	drain(t, m, stageCmd)
	if !slices.ContainsFunc(m.stage.allFiles, func(f model.FileChange) bool { return f.Path == "baseline.go" && f.Staged }) {
		t.Fatalf("expected baseline.go to be staged in w.dirty, got %+v", m.stage.allFiles)
	}

	// Switching back to w.clean still shows Pushing… until pushCmd completes.
	for i, r := range m.rows {
		if r.target() == w.clean {
			m.selected = i
			drain(t, m, m.activate(r, true))
			break
		}
	}
	if got := m.activeBusy(); got != "Pushing…" {
		t.Fatalf("expected w.clean to still report Pushing… after returning, got %q", got)
	}

	// Now let w.clean push finish and deliver its message.
	drain(t, m, pushCmd)
	if got := m.activeBusy(); got != "" {
		t.Fatalf("expected w.clean activeBusy to clear after push completes, got %q", got)
	}
	if got := gitIn(remote, "rev-parse", "refs/heads/main"); got != gitIn(w.clean, "rev-parse", "HEAD") {
		t.Fatalf("remote HEAD = %s, want %s", got, gitIn(w.clean, "rev-parse", "HEAD"))
	}
}

func TestTUIPushDialogWorktreeBranchTargetsAndForce(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.svc.Close() })
	m.configPath = w.configPath

	runner := gitexec.NewRunner(2)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
		return strings.TrimSpace(out)
	}

	remote := filepath.Join(t.TempDir(), "origin.git")
	gitIn(w.clean, "init", "--bare", remote)
	gitIn(w.clean, "remote", "add", "origin", remote)
	gitIn(w.clean, "push", "-u", "origin", "main")
	gitIn(w.clean, "branch", "topic")
	gitIn(w.clean, "tag", "v2.0.0")

	for i, r := range m.rows {
		if r.target() == w.clean {
			m.selected = i
			drain(t, m, m.activate(r, true))
			break
		}
	}

	// Open Push dialog: defaults to checked-out branch `main` and `default (origin/main)`.
	keys(t, m, "P")
	if m.dialog == nil || m.dialog.kind != "push" || m.dialog.push == nil {
		t.Fatalf("expected push dialog, got %+v", m.dialog)
	}
	if got := m.dialog.push.branches[m.dialog.push.branchIdx].Name; got != "main" {
		t.Fatalf("default branch = %q, want main", got)
	}
	if got := m.dialog.push.targets[m.dialog.push.targetIdx].Label; got != "default (origin/main)" {
		t.Fatalf("default target = %q, want default (origin/main)", got)
	}
	rendered := ansi.Strip(m.dialogView(72, 20))
	if strings.Contains(rendered, "Push your local changes") {
		t.Fatalf("TUI Push dialog should omit boilerplate subtitle:\n%s", rendered)
	}
	for _, want := range []string{"Branch", "main", "To", "origin/main", "default", "Push all tags", "--tags", "Force push", "--force-with-lease"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("TUI Push dialog missing %q:\n%s", want, rendered)
		}
	}

	// Switch branch to `topic`, toggle Push all tags (`t`), and confirm with Enter.
	keys(t, m, "l", "t", "enter")
	if m.lastErr != nil {
		t.Fatalf("push topic with tags failed: %+v", m.lastErr)
	}
	if got := gitIn(remote, "rev-parse", "refs/heads/topic"); got != gitIn(w.clean, "rev-parse", "refs/heads/topic") {
		t.Fatalf("remote topic = %s, want local topic", got)
	}
	if got := gitIn(remote, "rev-parse", "refs/tags/v2.0.0"); got == "" {
		t.Fatal("expected tag v2.0.0 to be pushed via Push all tags")
	}

	// Amend `main`, reopen Push dialog: PushAllTags must persist (true), Force push must start unchecked.
	if saved, err := config.Load(w.configPath); err != nil || !saved.UI.PushAllTags {
		t.Fatalf("config after push with tags = %+v, %v; want PushAllTags=true", saved, err)
	}
	writeFile(t, w.clean, "amended.txt", "amended\n")
	gitIn(w.clean, "add", "amended.txt")
	gitIn(w.clean, "commit", "--amend", "--no-edit")
	drain(t, m, m.loadRepo())
	keys(t, m, "P")
	if m.dialog == nil || m.dialog.push == nil || !m.dialog.push.pushAllTags || m.dialog.push.forcePush || m.dialog.destructive {
		t.Fatalf("expected PushAllTags=true and ForcePush=false on reopen, got %+v", m.dialog)
	}
	// Toggle Push all tags OFF (`t`) and Force push ON (`F`), then push.
	keys(t, m, "t", "F")
	if m.dialog.push.pushAllTags || !m.dialog.push.forcePush || !m.dialog.destructive {
		t.Fatal("t/F did not update PushAllTags and Force push")
	}
	keys(t, m, "enter")
	if m.lastErr != nil {
		t.Fatalf("force-with-lease push failed: %+v", m.lastErr)
	}
	if saved, err := config.Load(w.configPath); err != nil || saved.UI.PushAllTags {
		t.Fatalf("config after push without tags = %+v, %v; want PushAllTags=false", saved, err)
	}
	if got := gitIn(remote, "rev-parse", "refs/heads/main"); got != gitIn(w.clean, "rev-parse", "HEAD") {
		t.Fatalf("remote main after force-with-lease = %s, want %s", got, gitIn(w.clean, "rev-parse", "HEAD"))
	}
}
