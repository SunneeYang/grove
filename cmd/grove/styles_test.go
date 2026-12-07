package main

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/core/model"
)

func TestStylesHelpers(t *testing.T) {
	st := NewStyles()

	if got := st.RenderHealthDot(model.HealthOK); !strings.Contains(got, GlyphHealthOK) {
		t.Errorf("HealthOK dot = %q, want %q", got, GlyphHealthOK)
	}
	if got := st.RenderHealthDot(model.HealthWarn); !strings.Contains(got, GlyphHealthWarn) {
		t.Errorf("HealthWarn dot = %q, want %q", got, GlyphHealthWarn)
	}
	if got := st.RenderHealthDot(model.HealthError); !strings.Contains(got, GlyphHealthErr) {
		t.Errorf("HealthError dot = %q, want %q", got, GlyphHealthErr)
	}

	if got := st.RenderGitStatus(2, 0, 1); !strings.Contains(got, "S2") || strings.Contains(got, "U0") || !strings.Contains(got, "?1") {
		t.Errorf("RenderGitStatus(2,0,1) = %q", got)
	}
	if got := st.RenderGitStatus(0, 0, 0); got != "" {
		t.Errorf("RenderGitStatus(0,0,0) = %q, want empty", got)
	}

	if got := st.RenderAheadBehind(3, 1); !strings.Contains(got, "↑3") || !strings.Contains(got, "↓1") {
		t.Errorf("RenderAheadBehind(3,1) = %q", got)
	}
	if got := st.RenderAheadBehind(0, 0); got != "" {
		t.Errorf("RenderAheadBehind(0,0) = %q, want empty", got)
	}

	if got := st.RenderWorktreeBadge(1); got != "" {
		t.Errorf("RenderWorktreeBadge(1) = %q, want empty", got)
	}
	if got := st.RenderWorktreeBadge(3); !strings.Contains(got, "3wt") {
		t.Errorf("RenderWorktreeBadge(3) = %q, want 3wt", got)
	}

	diffLine := st.RenderDiffLine(model.DiffLine{
		Kind:    model.DiffAddition,
		Text:    "return nil",
		NewLine: 105,
		Tokens: []model.HighlightToken{
			{Text: "return", Type: "Keyword"},
			{Text: " ", Type: "Text"},
			{Text: "nil", Type: "KeywordConstant"},
		},
	}, 60)
	if !strings.Contains(diffLine, "105") || !strings.Contains(diffLine, "+") || !strings.Contains(diffLine, "return") {
		t.Errorf("RenderDiffLine unexpected output: %q", diffLine)
	}

	metaLine := st.RenderDiffLine(model.DiffLine{
		Kind: model.DiffMeta,
		Text: "@@ -10,4 +10,6 @@ func main()",
	}, 60)
	if !strings.Contains(metaLine, "@@ -10,4 +10,6 @@") {
		t.Errorf("RenderDiffLine meta unexpected: %q", metaLine)
	}

	hint := st.RenderKeyHint("j/k", "move")
	if !strings.Contains(hint, "j/k") || !strings.Contains(hint, "move") {
		t.Errorf("RenderKeyHint = %q", hint)
	}
}

func TestFormatBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1536, "1.5 KB"},
		{5 * 1024 * 1024, "5.0 MB"},
		{8804682956, "8.2 GB"},
	}
	for _, tc := range cases {
		if got := FormatBytes(tc.in); got != tc.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTUIFileRowPolish(t *testing.T) {
	m := app{styles: NewStyles(), preview: preview{
		path: "/work/repo",
		files: []model.FileChange{
			{Path: "added.go", Status: "A", Additions: 2},
			{Path: "deleted.go", Status: "D", Deletions: 3, Staged: true},
		},
	}}
	row := ansi.Strip(m.workspaceRow(repoRow{group: "repo"}, true, 36))
	if !strings.HasPrefix(row, GlyphSelectBar+" ") {
		t.Errorf("selected workspace row lacks a gap after the marker: %q", row)
	}

	m.preview.file = 1
	view := ansi.Strip(m.previewView(40, 12))
	assertContains(t, view, "+2", "-3 · staged")
	if strings.Contains(view, "+0") || strings.Contains(view, "-0") {
		t.Errorf("preview shows zero delta counts:\n%s", view)
	}
}

func TestTUIVisualSnapshots(t *testing.T) {
	w := newTestWorkspace(t)
	m := newApp(t.Context(), w.cfg, w.svc, "")
	drain(t, m, m.Init())

	// Stress long repo & branch truncation + expanded worktrees alongside normal repos.
	m.repos = append(m.repos, model.RepoSummary{
		Name:           "very-long-repository-name-for-truncation-check",
		Group:          "alpha",
		Path:           "/tmp/long-repo",
		Branch:         "feature/extremely-long-branch-name-that-must-clip",
		StagedCount:    3,
		UnstagedCount:  12,
		UntrackedCount: 2,
		Ahead:          4,
		Behind:         1,
		WorktreeCount:  3,
		HealthStatus:   model.HealthWarn,
		Worktrees: []model.WorktreeInfo{
			{Path: "/tmp/long-repo", Branch: "main", IsMain: true},
			{Path: "/tmp/long-repo-wt1", Branch: "feature/agent-wt-super-long-name", IsDirty: true, IsMerged: true},
			{Path: "/tmp/long-repo-wt2", Branch: "fix/prunable", IsPrunable: true},
		},
	})
	m.expanded["/tmp/long-repo"] = true
	m.rebuildRows()

	for _, tc := range []struct {
		name      string
		size      tea.WindowSizeMsg
		focusDiff bool
	}{
		{"80x24-list", tea.WindowSizeMsg{Width: 80, Height: 24}, false},
		{"80x24-diff", tea.WindowSizeMsg{Width: 80, Height: 24}, true},
		{"140x40-split-repos", tea.WindowSizeMsg{Width: 140, Height: 40}, false},
		{"140x40-split-diff", tea.WindowSizeMsg{Width: 140, Height: 40}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.Update(tc.size)
			m.focusDiff = tc.focusDiff
			view := m.View()
			t.Logf("\n%s", ansi.Strip(view))
			lines := strings.Split(view, "\n")
			if len(lines) != tc.size.Height {
				t.Fatalf("got %d lines, want %d:\n%s", len(lines), tc.size.Height, view)
			}
			for i, line := range lines {
				if lw := lipgloss.Width(line); lw > tc.size.Width {
					t.Errorf("line %d width %d > %d: %q", i, lw, tc.size.Width, ansi.Strip(line))
				}
			}
			footer := ansi.Strip(lines[len(lines)-1])
			if strings.Contains(footer, "…") {
				t.Errorf("footer mid-word truncated at %dx%d: %q", tc.size.Width, tc.size.Height, footer)
			}
		})
	}

	// Verify Health modal checkboxes, dividers, and safety footnote at 80x24.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.focusDiff = false
	drain(t, m, press(m, "H"))
	healthView := ansi.Strip(m.View())
	t.Logf("\n%s", healthView)
	assertContains(t, healthView, "[✓]", "[ ]", "protected", "Health")
	drain(t, m, special(m, tea.KeyEsc))

	// Verify CLI status & health tables render hairline divider cleanly.
	var buf bytes.Buffer
	if err := printStatus(&buf, NewStyles(), m.repos, "", false); err != nil {
		t.Fatal(err)
	}
	t.Logf("\n%s", ansi.Strip(buf.String()))
	assertContains(t, ansi.Strip(buf.String()), "─────", "dirty-repo", "clean-repo")
}
