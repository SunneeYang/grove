package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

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

func drain(t *testing.T, m *app, cmd tea.Cmd) {
	t.Helper()
	for count := 0; cmd != nil; count++ {
		if count >= 8 {
			t.Fatal("command did not settle")
		}
		_, cmd = m.Update(cmd())
	}
}

func TestTUIFiltersWorktreesAndHealth(t *testing.T) {
	w := newTestWorkspace(t)
	tree, err := w.svc.worktree.Create(t.Context(), w.dirty, worktree.CreateOptions{Branch: "feature/sidebar", NewBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	m := newApp(t.Context(), w.cfg, w.svc, "")
	drain(t, m, m.Init())
	if len(m.repos) != 2 || m.current().repo.Name != "dirty-repo" {
		t.Fatalf("initial selection: %#v", m.current())
	}
	drain(t, m, press(m, "1"))
	if m.group != "alpha" || !strings.Contains(m.View(), "1:alpha") {
		t.Fatalf("wrong tab: %s", m.group)
	}
	drain(t, m, press(m, "0"))
	drain(t, m, press(m, "d"))
	if !m.dirtyOnly || strings.Contains(m.View(), "clean-repo") {
		t.Fatalf("dirty filter:\n%s", m.View())
	}
	drain(t, m, press(m, "/"))
	drain(t, m, press(m, "bta"))
	if !m.searching || len(m.rows) != 0 {
		t.Fatalf("search did not combine with dirty filter: %#v", m.rows)
	}
	drain(t, m, special(m, tea.KeyEsc))
	drain(t, m, press(m, "d"))
	drain(t, m, press(m, "/"))
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("bta mn"), Paste: true})
	drain(t, m, cmd)
	drain(t, m, special(m, tea.KeyEnter))
	if m.searching || m.query != "bta mn" || m.current().repo.Name != "clean-repo" {
		t.Fatalf("fuzzy search did not select beta/main: %#v", m.current())
	}
	drain(t, m, special(m, tea.KeyEsc))
	drain(t, m, press(m, "1"))
	drain(t, m, special(m, tea.KeySpace))
	if len(m.rows) != 4 || !strings.Contains(m.View(), "feature/sidebar") {
		t.Fatalf("expanded worktrees:\n%s", m.View())
	}
	drain(t, m, press(m, "j"))
	drain(t, m, special(m, tea.KeyDown))
	if m.current().target() != tree.Path || m.preview.path != tree.Path {
		t.Fatalf("worktree preview selected %q, want %q", m.preview.path, tree.Path)
	}
	drain(t, m, press(m, "H"))
	if m.dialog == nil || m.dialog.report.Status != model.HealthWarn {
		t.Fatalf("health dialog: %#v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Health", ".git/objects", "1 cleanable refs", "Dry run")
	drain(t, m, special(m, tea.KeyEsc))
	cmd = press(m, "q")
	if cmd == nil {
		t.Fatal("q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not request quit")
	}
}

func TestTUIDiffLoadingStagingAndLayout(t *testing.T) {
	w := newTestWorkspace(t)
	m := newApp(t.Context(), w.cfg, w.svc, "alpha")
	drain(t, m, m.Init())
	if len(m.preview.files) != 3 || len(m.preview.lines) == 0 {
		t.Fatalf("initial diff was not loaded: %#v", m.preview)
	}
	first := m.preview.files[m.preview.file]
	if first.Path != "baseline.go" || first.Staged {
		t.Fatalf("unexpected first change: %#v", first)
	}
	hasTokens := false
	for _, line := range m.preview.lines {
		hasTokens = hasTokens || len(line.Tokens) > 0
	}
	if !hasTokens {
		t.Fatal("diff was not syntax highlighted")
	}

	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 24}, {Width: 65, Height: 17}, {Width: 10, Height: 5}} {
		m.Update(size)
		if size.Width < splitWidth {
			m.focusDiff = true
		}
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) != size.Height || lipgloss.Width(view) > size.Width {
			t.Fatalf("layout for %dx%d has %dx%d:\n%s", size.Width, size.Height, lipgloss.Width(view), len(lines), view)
		}
		if size.Width >= 65 {
			assertContains(t, ansi.Strip(view), "baseline.go", "var Unstaged")
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 65, Height: 17})
	m.focusDiff = false
	drain(t, m, special(m, tea.KeyTab))
	drain(t, m, press(m, "n"))
	if m.preview.file != 1 {
		t.Fatalf("next file index: %d", m.preview.file)
	}
	drain(t, m, press(m, "p"))
	drain(t, m, press(m, "s"))
	if !m.preview.files[m.preview.file].Staged || m.current().repo.StagedCount != 2 {
		t.Fatalf("stage did not refresh preview and telemetry: %#v", m.preview.files)
	}
	drain(t, m, press(m, "s"))
	if m.preview.files[m.preview.file].Staged || m.current().repo.StagedCount != 1 {
		t.Fatalf("unstage did not refresh preview and telemetry: %#v", m.preview.files)
	}
	drain(t, m, press(m, "c"))
	drain(t, m, press(m, "Commit staged file"))
	drain(t, m, special(m, tea.KeyEnter))
	assertContains(t, strings.Join(m.dialog.results, "\n"), "Committed")
	if m.current().repo.StagedCount != 0 || m.current().repo.UnstagedCount != 1 {
		t.Fatalf("commit did not refresh telemetry: %#v", m.current().repo)
	}
}

func TestTUIDiffTruncationAndStaleResponse(t *testing.T) {
	w := newTestWorkspace(t)
	w.cfg.Diff.MaxFileBytes = 16
	m := newApp(t.Context(), w.cfg, newServices(w.cfg), "")
	drain(t, m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	assertContains(t, ansi.Strip(m.View()), "Diff collapsed", "L to load")
	drain(t, m, special(m, tea.KeyTab))
	cmd := press(m, "L")
	if cmd == nil {
		t.Fatal("L did not load diff")
	}
	msg := cmd()
	drain(t, m, press(m, "2"))
	m.Update(msg)
	if len(m.preview.files) != 0 || filepath.Base(m.preview.path) != "clean-repo" {
		t.Fatalf("stale diff replaced current preview: %#v", m.preview)
	}
	drain(t, m, press(m, "1"))
	drain(t, m, press(m, "L"))
	if m.preview.result.TooLarge || len(m.preview.lines) == 0 {
		t.Fatalf("force load failed: %#v", m.preview.result)
	}
}

func TestTUIWorktreeCreationAndDirtyRemoval(t *testing.T) {
	w := newTestWorkspace(t)
	m := newApp(t.Context(), w.cfg, w.svc, "alpha")
	drain(t, m, m.Init())
	drain(t, m, press(m, "w"))
	drain(t, m, press(m, "c"))
	drain(t, m, press(m, "feature/create"))
	drain(t, m, special(m, tea.KeyEnter))
	assertContains(t, ansi.Strip(m.View()), "Created worktree")
	drain(t, m, special(m, tea.KeyEsc))

	if len(m.current().repo.Worktrees) != 2 {
		t.Fatal("worktree creation did not refresh workspace")
	}
	linked := m.current().repo.Worktrees[1]
	writeFile(t, linked.Path, "local.txt", "uncommitted\n")
	drain(t, m, press(m, "w"))
	drain(t, m, special(m, tea.KeyEnter))
	if !m.dialog.confirm || !m.dialog.trees[m.dialog.index].IsDirty {
		t.Fatalf("dirty confirmation missing: %#v", m.dialog)
	}
	if cmd := special(m, tea.KeyEnter); cmd != nil {
		t.Fatal("dirty worktree could be removed without force")
	}
	drain(t, m, press(m, "F"))
	drain(t, m, special(m, tea.KeyEnter))
	if _, err := os.Stat(linked.Path); !os.IsNotExist(err) {
		t.Fatalf("confirmed removal did not remove worktree: %v", err)
	}
	if len(m.current().repo.Worktrees) != 1 {
		t.Fatal("worktree removal did not refresh workspace")
	}
}

func TestTUIHealthDryRun(t *testing.T) {
	w := newTestWorkspace(t)
	m := newApp(t.Context(), w.cfg, w.svc, "alpha")
	drain(t, m, m.Init())
	drain(t, m, press(m, "H"))
	drain(t, m, press(m, "j"))
	drain(t, m, press(m, "j"))
	drain(t, m, special(m, tea.KeySpace))
	for range 4 {
		drain(t, m, special(m, tea.KeyDown))
	}
	drain(t, m, special(m, tea.KeySpace))
	drain(t, m, special(m, tea.KeyEnter))
	assertContains(t, strings.Join(m.dialog.results, "\n"), "Dry run", "Would delete refs/codex/cleanup")
	if _, err := os.Stat(filepath.Join(w.dirty, ".git/refs/codex/cleanup")); err != nil {
		t.Fatalf("dry run removed ref: %v", err)
	}
}
