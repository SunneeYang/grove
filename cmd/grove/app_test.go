package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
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
	m := newApp(t.Context(), w.cfg, w.svc, group)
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
	head, err := w.svc.branch.ResolveRefSHA(t.Context(), w.dirty, "HEAD")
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
	if err := w.svc.diff.StageFiles(t.Context(), w.clean, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	second, err := w.svc.diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Second commit"})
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
	if _, err := w.svc.branch.CreateBranch(t.Context(), w.dirty, "topic", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	tree, err := w.svc.worktree.Create(t.Context(), w.dirty, worktree.CreateOptions{Branch: "feature/sidebar", NewBranch: true})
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
	assertContains(t, ansi.Strip(m.View()), "Stash & Switch", "3 local changes", "Include untracked")
	keys(t, m, "enter")
	if m.data.branch != "topic" || m.data.dirty || len(m.data.stashes) != 1 {
		t.Fatalf("stash/switch: branch=%s dirty=%v stashes=%+v", m.data.branch, m.data.dirty, m.data.stashes)
	}
	keys(t, m, "esc")
	item := m.data.stashes[0]
	chooseRef(t, m, "stash", item.Ref+" "+item.Message)
	keys(t, m, "enter")
	if m.stage.mode != stageStash || len(m.stage.files) != 3 {
		t.Fatalf("stash preview: %+v", m.stage)
	}
	assertContains(t, ansi.Strip(m.View()), "Stash Preview", item.Ref, "[Space] Apply")
	keys(t, m, "g")
	if len(m.data.stashes) != 0 || !m.data.dirty {
		t.Fatalf("pop: stashes=%+v dirty=%v", m.data.stashes, m.data.dirty)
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
	detail, err := w.svc.history.GetCommitDetail(t.Context(), w.dirty, "HEAD")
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
	m := newApp(t.Context(), w.cfg, newServices(w.cfg), "alpha")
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

func TestTUICommitPagination(t *testing.T) {
	w := newTestWorkspace(t)
	for i := range commitPage {
		writeFile(t, w.clean, "count.txt", strconv.Itoa(i)+"\n")
		if err := w.svc.diff.StageFiles(t.Context(), w.clean, []string{"count.txt"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Count " + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	m := newApp(t.Context(), w.cfg, w.svc, "beta")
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
	if err := w.svc.diff.StageFiles(t.Context(), w.clean, paths); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Six file changes"}); err != nil {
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
	dir := t.TempDir()
	record := filepath.Join(dir, "launcher.log")
	t.Setenv("PATH", dir)
	t.Setenv("GROVE_TEST_MR_LOG", record)
	const url = "https://example.invalid/compare/main...topic?expand=1&pr=1"
	if err := openMRURL(t.Context(), url); err == nil || !strings.Contains(err.Error(), "xdg-open") {
		t.Fatalf("missing launcher returned %v", err)
	}
	for _, launcher := range []string{"xdg-open", "open"} {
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
	// Commits: Enter views files, Space checks out detached, g opens Reset, t opens Revert.
	keys(t, m, "3", "enter")
	if m.stage.focus != stageFiles {
		t.Fatalf("Enter in graph focused %v, want stageFiles", m.stage.focus)
	}
	keys(t, m, "tab", "tab", "space")
	if m.dialog == nil || m.dialog.title != "Checkout Commit" {
		t.Fatalf("Space in graph dialog = %+v", m.dialog)
	}
	keys(t, m, "esc", "g")
	if m.dialog == nil || m.dialog.kind != "reset" {
		t.Fatalf("g in graph dialog = %+v", m.dialog)
	}
	keys(t, m, "esc", "t")
	if m.dialog == nil || m.dialog.title != "Revert Commit" {
		t.Fatalf("t in graph dialog = %+v", m.dialog)
	}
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
	if _, err := w.svc.branch.CreateBranch(t.Context(), w.dirty, "side", "HEAD", false); err != nil {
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
	keys(t, m, "esc", "ctrl+r")
	if len(m.repos) == 0 {
		t.Fatal("Ctrl+R rescan left no repositories")
	}
}

func TestTUIDeleteBranchWithRemote(t *testing.T) {
	w := newTestWorkspace(t)
	runner := gitexec.NewRunner(1)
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

	m := newApp(t.Context(), w.cfg, w.svc, "beta")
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
