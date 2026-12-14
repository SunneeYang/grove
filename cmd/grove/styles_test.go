package main

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	remoteruntime "grove/internal/remote/runtime"
)

func useDarkTrueColor(t *testing.T) {
	t.Helper()
	previous := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	renderer := lipgloss.NewRenderer(io.Discard)
	renderer.SetHasDarkBackground(true)
	renderer.SetColorProfile(termenv.TrueColor)
	lipgloss.SetDefaultRenderer(renderer)
}

type glyphStyle struct {
	fg, bg string
	bold   bool
}

// Track the SGR state for each printed rune, since resets between styled spans
// are harmless only when the next span restores the style before printing.
func glyphStyles(text string) []glyphStyle {
	var styles []glyphStyle
	var state glyphStyle
	for text != "" {
		plain, tail, found := strings.Cut(text, "\x1b[")
		for range plain {
			styles = append(styles, state)
		}
		if !found {
			break
		}
		params, rest, _ := strings.Cut(tail, "m")
		text = rest
		codes := strings.Split(params, ";")
		for i := 0; i < len(codes); i++ {
			switch codes[i] {
			case "", "0":
				state = glyphStyle{}
			case "1":
				state.bold = true
			case "22":
				state.bold = false
			case "39":
				state.fg = ""
			case "49":
				state.bg = ""
			case "38", "48":
				if i+4 < len(codes) && codes[i+1] == "2" {
					color := strings.Join(codes[i+2:i+5], ";")
					if codes[i] == "38" {
						state.fg = color
					} else {
						state.bg = color
					}
					i += 4
				}
			}
		}
	}
	return styles
}

func TestPaneTitleRetainsANSIStyles(t *testing.T) {
	useDarkTrueColor(t)
	for _, tc := range []struct {
		width, paneWidth int
		pane             paneFocus
		rail, crumb      bool
		badge, title     string
		focused          bool
	}{
		{140, 85, paneStage, false, false, "[3]", "All Commits", true},
		{140, 32, paneWorkspaces, false, false, "[1]", "Workspaces", false},
		{120, 32, paneRefs, true, false, "[2]", "Refs", true},
		{80, 80, paneStage, false, true, "★[3]", "All Commits", true},
	} {
		m := app{width: tc.width, styles: NewStyles(), focus: paneStage, rail: paneRefs, stage: newStage()}
		if tc.rail {
			m.focus = paneRefs
		}
		header := strings.SplitN(m.renderPane(tc.pane, tc.paneWidth, 10, tc.rail, tc.crumb), "\n", 2)[0]
		plain := ansi.Strip(header)
		styles := glyphStyles(header)
		check := func(label string, color lipgloss.AdaptiveColor, bold bool) {
			t.Helper()
			rgb := glyphStyles(lipgloss.NewStyle().Foreground(color).Render("x"))[0].fg
			index := strings.Index(plain, label)
			if index < 0 {
				t.Fatalf("missing %q in %q", label, plain)
			}
			start := len([]rune(plain[:index]))
			for i := range []rune(label) {
				if got := styles[start+i]; got.fg != rgb || got.bold != bold {
					t.Errorf("%q at %d columns has style %+v, want color %s bold=%t. Raw: %q", label, tc.width, got, rgb, bold, header)
					break
				}
			}
		}
		if tc.focused {
			check(tc.badge, tuiAccent, true)
			check(tc.title, tuiTextPrimary, true)
		} else {
			check(tc.badge, tuiTextMuted, false)
			check(tc.title, tuiTextSecondary, false)
		}
	}
}

func TestSelectedRowsAndDiffBarKeepBackground(t *testing.T) {
	useDarkTrueColor(t)
	m := app{styles: NewStyles(), focus: paneRefs, stage: newStage()}
	check := func(t *testing.T, row string, background lipgloss.AdaptiveColor, width int) {
		t.Helper()
		assertViewSize(t, row, width, 1)
		rgb := glyphStyles(lipgloss.NewStyle().Background(background).Render("x"))[0].bg
		for i, style := range glyphStyles(row) {
			if style.bg != rgb {
				t.Fatalf("rune %d has background %q, want %q. Raw: %q", i, style.bg, rgb, row)
			}
		}
	}
	for _, kind := range []string{"section", "remote", "branch-dir", "changes", "commits", "branch", "tag", "stash", "more-tags"} {
		t.Run(kind, func(t *testing.T) {
			m.focus = paneRefs
			row := []refRow{{kind: kind, name: "Sample with spaces", count: 3, branch: model.BranchInfo{IsCurrent: true, Ahead: 2, Behind: 1}}}
			check(t, m.refLines(row, 42, 1)[0], tuiSelectedBg, 42)
			m.focus = paneStage
			check(t, m.refLines(row, 42, 1)[0], tuiSelectedBgDim, 42)
		})
	}
	m.stage.files = []model.FileChange{{Path: "sample.go", Status: "M", Additions: 3, Deletions: 2}}
	bar := m.patchLines(52, 1)[0]
	assertContains(t, ansi.Strip(bar), "sample.go", "M sample.go +3 −2")
	check(t, bar, tuiBgPane, 52)

	enabled := model.LFSStatus{Installed: true, Enabled: true}
	for _, d := range []*dialog{
		{kind: "pull"}, {kind: "batch"}, {kind: "reset"}, {kind: "flow"}, {kind: "health"},
		{kind: "worktrees", trees: []model.WorktreeInfo{{Path: "/work/example", Branch: "main", IsMain: true, IsDirty: true}}},
		{kind: "lfs", lfs: enabled, lfsFiles: []model.LFSFile{{Path: "an LFS asset.png", SizeBytes: 1000, Downloaded: true}}},
		{kind: "lfs", lfs: enabled, locks: true, lfsLocks: []model.LFSLock{{Path: "book.png", Owner: "Sample User", ID: "7"}}},
	} {
		t.Run(d.kind, func(t *testing.T) {
			_, _, lines, active, _ := m.dialogContent(d, 62)
			check(t, lines[active], tuiSelectedBg, 62)
		})
	}
}

func TestRefBadgeClippingPreservesClosingBracket(t *testing.T) {
	refs := []string{"origin/very-long-branch-name", "origin/HEAD", "tag: 版本一", "main", "another"}
	s := NewStyles()
	badge := regexp.MustCompile(`^(?:\[[^\]]+\]|\+[0-9]+)(?:\s+|$)`)
	for budget := range 65 {
		out := ansi.Strip(s.refBadges(refs, 1, budget))
		if lipgloss.Width(out) > budget || strings.Contains(out, "origin/HEAD") {
			t.Fatalf("budget %d produced %q", budget, out)
		}
		for rest := strings.TrimSpace(out); rest != ""; {
			match := badge.FindString(rest)
			if match == "" {
				t.Fatalf("budget %d produced malformed badge %q", budget, out)
			}
			rest = rest[len(match):]
		}
	}
	assertContains(t, ansi.Strip(s.refBadges(refs, 1, 13)), "…]", "+3")
	if out := ansi.Strip(s.refBadges(refs, 1, 3)); out != "+4 " {
		t.Errorf("counter-only budget = %q, want %q", out, "+4 ")
	}
}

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

func TestV10Snapshots(t *testing.T) {
	_, m := appFixture(t, "alpha")
	saved := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(saved) })
	hash := m.selectedCommit().Hash
	m.stage.a = revision{hash, "main"}
	m.stage.b = revision{"abcdef0123456789", "feature/very-long-target"}
	baseStage := m.stage
	for _, mode := range []string{"light", "dark", "NO_COLOR"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			renderer := lipgloss.NewRenderer(io.Discard)
			renderer.SetHasDarkBackground(mode == "dark")
			if mode == "NO_COLOR" {
				t.Setenv("NO_COLOR", "1")
			} else {
				renderer.SetColorProfile(termenv.TrueColor)
			}
			lipgloss.SetDefaultRenderer(renderer)
			m.styles = NewStyles()
			for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 104, Height: 30}, {Width: 120, Height: 36}, {Width: 140, Height: 38}, {Width: 144, Height: 40}, {Width: 160, Height: 48}} {
				t.Run(fmt.Sprintf("%dx%d", size.Width, size.Height), func(t *testing.T) {
					m.Update(size)
					for _, state := range []struct {
						name  string
						focus paneFocus
						apply func()
						text  []string
					}{
						{"workspaces", paneWorkspaces, func() {}, []string{"Workspaces", "dirty-repo"}},
						{"refs", paneRefs, func() {}, []string{"Refs", "Local Changes"}},
						{"commits", paneStage, func() {}, []string{"All Commits", "◎", "Initial commit", "[By Date]"}},
						{"zoom-graph", paneStage, func() { m.zoom = true }, []string{"[ZOOM]", "◎"}},
						{"zoom-files", paneStage, func() { m.zoom = true; m.stage.focus = stageFiles }, []string{"[ZOOM]", "baseline.go"}},
						{"zoom-diff", paneStage, func() { m.zoom = true; m.stage.focus = stageDiff }, []string{"[ZOOM]", "Split"}},
						{"compare", paneStage, func() { m.stage.a, m.stage.b = baseStage.a, baseStage.b }, []string{"[A]", "Comparing", "↔"}},
						{"conflict", paneStage, func() {
							m.data.op = model.RepoOperationState{Kind: model.OpMerge, InProgress: true, ConflictFiles: []string{"baseline.go"}}
						}, []string{"MERGE CONFLICT", "[C] Continue", "[A] Abort"}},
						{"stash", paneStage, func() {
							m.stage.mode = stageStash
							m.stage.focus = stageFiles
							m.stage.stash = model.StashItem{Ref: "stash@{0}", Branch: "main", Message: "Saved fixture"}
						}, []string{"Stash Preview", "stash@{0}", "[g] Pop"}},
						{"help", paneStage, func() { m.dialog = &dialog{kind: "help"} }, []string{"Keyboard Shortcuts", "Navigation & Panes", "Local Changes & Diff"}},
						{"commit-modal", paneStage, func() { m.openCommit(false) }, []string{"Commit Changes", "Amend previous commit", "Esc cancel"}},
						{"palette-modal", paneStage, func() { m.dialog = &dialog{kind: "palette", query: "settings"} }, []string{"Command Palette", "Settings"}},
						{"settings-modal", paneStage, func() { m.openSettings(settingsAppearance) }, []string{"Settings", "Theme", "System", "Light", "Dark", "Ctrl+S"}},
						{"open-in-modal", paneStage, func() { m.dialog = &dialog{kind: "open-in"} }, []string{"Open In", workspace.FileManagerName(), "Configure Apps"}},
						{"onboarding-modal", paneStage, func() { m.dialog = &dialog{kind: "onboarding", settings: &settingsState{}} }, []string{"Welcome to Grove", "Add Current Directory", "Save & Scan"}},
					} {
						t.Run(state.name, func(t *testing.T) {
							m.stage = baseStage
							m.stage.a, m.stage.b = revision{}, revision{}
							m.zoom, m.dialog, m.data.op = false, nil, model.RepoOperationState{}
							m.jumpFocus(state.focus)
							state.apply()
							view := m.View()
							assertViewSize(t, view, size.Width, size.Height)
							plain := ansi.Strip(view)
							terms := state.text
							if state.name == "workspaces" && size.Width >= narrowWidth && size.Width < wideWidth {
								terms = []string{"[1] Repos │ [2] Refs", "dirty-repo"}
							}
							assertContains(t, plain, terms...)
							if (mode == "NO_COLOR") != !strings.Contains(view, "\x1b[") {
								t.Fatalf("unexpected color output for %s", mode)
							}
							footer := strings.Split(plain, "\n")[size.Height-1]
							if strings.Contains(footer, "…") {
								t.Errorf("footer cuts a hint: %q", footer)
							}
						})
					}
				})
			}
		})
	}
}

func assertViewSize(t *testing.T, view string, w, h int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != h {
		t.Errorf("height %d want %d\n%s", len(lines), h, ansi.Strip(view))
	}
	for i, line := range lines {
		if width := lipgloss.Width(line); width != w {
			t.Errorf("line %d width %d want %d: %q", i, width, w, ansi.Strip(line))
		}
	}
}

func TestV10FrameClippingAndTerminalSafety(t *testing.T) {
	st := NewStyles()
	for _, w := range []int{1, 4, 8, 80} {
		out := renderPaneFrame(strings.Repeat("雪", 80), "right label", "7/12", []string{strings.Repeat("語", 80)}, w, 4, true)
		assertViewSize(t, out, w, 4)
	}
	malicious := "text\x1b]52;c;bad\x07\r\n"
	line := model.DiffLine{Kind: model.DiffAddition, Text: malicious, Tokens: []model.HighlightToken{{Text: malicious}}}
	if got := ansi.Strip(st.RenderDiffLine(line, 42)); strings.ContainsAny(got, "\x1b\x07\r\n") || !strings.Contains(got, "�]52") {
		t.Fatalf("unsanitized diff: %q", got)
	}
	c := model.CommitItem{ShortHash: "123abcd", Subject: malicious, Refs: []string{"HEAD -> main", "origin/HEAD", "tag: v1.0.0"}, Graph: &model.CommitGraphRow{IsHead: true}}
	graph := ansi.Strip(st.renderGraphRow(c, 112, 1, true, true, "[A]", true))
	assertContains(t, graph, "◎", "[✓ main]", "[◇ v1.0.0]", "[A]")
	if strings.Contains(graph, "origin/HEAD") || strings.ContainsAny(graph, "\x1b\x07\r\n") {
		t.Fatalf("graph ref/control leak: %q", graph)
	}
}

func TestSplitDiffPairsAndActiveHunk(t *testing.T) {
	patch := []model.DiffHunk{
		{Header: "@@ -1,2 +1,1 @@", Lines: []model.DiffLine{
			{Kind: model.DiffDeletion, Text: "old1", OldLine: 1}, {Kind: model.DiffDeletion, Text: "old2", OldLine: 2},
			{Kind: model.DiffAddition, Text: "new1", NewLine: 1},
		}},
		{Header: "@@ -8 +7 @@", Lines: []model.DiffLine{{Kind: model.DiffContext, Text: "same", OldLine: 8, NewLine: 7}}},
	}
	rows, marks := prepareSplitDiff(patch)
	if len(rows) != 5 || marks[1] != 3 || rows[1].pair[0].Text != "old1" || rows[1].pair[1].Text != "new1" || rows[2].pair[1].Kind != "" {
		t.Fatalf("split rows: %+v, marks: %v", rows, marks)
	}
	out := NewStyles().renderSplitDiff(rows, 54, 5, 0, 0, 1)
	assertViewSize(t, strings.Join(out, "\n"), 54, 5)
	assertContains(t, ansi.Strip(out[1]), "old1", "new1", "│")
}

func TestRemoteUplinkBlueCueAndSixTabSettings(t *testing.T) {
	wantTabs := [6]string{"Hosts & Roots", "Git & Auth", "Workflow & Diff", "Health & Scan", "Appearance", "Shortcuts"}
	wantCompact := [6]string{"Hosts", "Git", "Flow", "Health", "Appear", "Keys"}
	if settingsTabs != wantTabs || compactSettingsTabs != wantCompact {
		t.Fatalf("settings tabs = %v / %v, want %v / %v", settingsTabs, compactSettingsTabs, wantTabs, wantCompact)
	}

	_, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	saved := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(saved) })

	remoteRepo := model.RepoSummary{Name: "grove", Path: "/srv/grove", Group: "core", Branch: "main", UnstagedCount: 2}
	cleanRemote := model.RepoSummary{Name: "api", Path: "/srv/api", Group: "core", Branch: "main"}
	m.cfg.Hosts = []config.HostConfig{
		{ID: "build-01", Name: "build-01", Kind: config.HostKindSSH, Enabled: false, SSHTarget: "dev@build-01"},
	}
	m.remoteMgr.SyncConfig(m.cfg)
	m.cfg.Hosts[0].Enabled = true
	localSnap, _ := m.remoteMgr.Snapshot(groveapp.LocalHostID)
	m.Update(remoteHostsChangedMsg{
		snapshots: []remoteruntime.HostSnapshot{
			localSnap,
			{
				Meta:   groveapp.HostMeta{ID: "build-01", Name: "build-01", Kind: groveapp.HostKindSSH, OS: "linux", PathSep: "/"},
				Config: m.cfg.Hosts[0],
				Status: groveapp.HostOnline,
				Repos:  []model.RepoSummary{remoteRepo, cleanRemote},
			},
		},
	})
	m.active = repoRow{hostID: "build-01", group: "core", repo: &remoteRepo}
	m.hostFolded["build-01"] = true

	for _, mode := range []string{"dark", "light", "NO_COLOR"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			renderer := lipgloss.NewRenderer(io.Discard)
			renderer.SetHasDarkBackground(mode == "dark")
			if mode == "NO_COLOR" {
				t.Setenv("NO_COLOR", "1")
			} else {
				renderer.SetColorProfile(termenv.TrueColor)
			}
			lipgloss.SetDefaultRenderer(renderer)
			m.styles = NewStyles()

			// 1. Verify Top Bar & Pane 2 (Refs) Uplink Blue remote host badge (and NO_COLOR bracketed prefix).
			m.width, m.height = 160, 48
			m.focus = paneRefs
			m.hostScope = ""
			bar := m.topBar()
			refsHeader := strings.SplitN(m.renderPane(paneRefs, 28, 12, false, false), "\n", 2)[0]
			refsNarrow := strings.SplitN(m.renderPane(paneRefs, 80, 12, false, true), "\n", 2)[0]
			for _, rendered := range []string{bar, refsHeader, refsNarrow} {
				plain := ansi.Strip(rendered)
				if !strings.Contains(plain, "[build-01]") {
					t.Fatalf("missing [build-01] badge in %q", plain)
				}
				if mode == "NO_COLOR" {
					if strings.Contains(rendered, "\x1b[") {
						t.Fatalf("NO_COLOR emitted ANSI escapes: %q", rendered)
					}
					continue
				}
				wantSample := glyphStyles(m.styles.HostRemoteBadge.Render("x"))[0]
				tealSample := glyphStyles(lipgloss.NewStyle().Foreground(tuiAccent).Render("x"))[0]
				if wantSample.fg == "" || wantSample.fg == tealSample.fg {
					t.Fatalf("HostRemoteBadge fg %q should differ from Local Teal %q", wantSample.fg, tealSample.fg)
				}
				idx := strings.Index(plain, "[build-01]")
				runesBefore := len([]rune(plain[:idx]))
				got := glyphStyles(rendered)[runesBefore]
				if got.fg != wantSample.fg || got.bg != wantSample.bg || !got.bold {
					t.Fatalf("%s remote badge style = %+v, want fg=%s bg=%s bold=true (raw: %q)",
						mode, got, wantSample.fg, wantSample.bg, rendered)
				}
			}

			// 2. Verify host row & Pane 1 (Workspaces) header use separated counts (no ambiguous 2·1) and show Host Scope.
			hostLine := ansi.Strip(m.renderHostRow(repoRow{hostID: "build-01", hostRow: true}, false, 32))
			if strings.Contains(hostLine, "2·1") || !strings.Contains(hostLine, "2 ●1") {
				t.Fatalf("expected separated counts '2 ●1' without dot-join in host row, got %q", hostLine)
			}
			m.hostScope = "build-01"
			wsHeader := ansi.Strip(strings.SplitN(m.renderPane(paneWorkspaces, 34, 12, false, false), "\n", 2)[0])
			if strings.Contains(wsHeader, "·") || !strings.Contains(wsHeader, "[@build-01]") || !strings.Contains(wsHeader, "2 ●1") {
				t.Fatalf("Pane 1 scoped header = %q, want [@build-01] and separated '2 ●1' without '·'", wsHeader)
			}
			m.hostScope = ""

			// 3. Verify all 6 Settings tabs render cleanly at 80x24 and 160x48 without overflow.
			for tab := range len(settingsTabs) {
				m.dialog = &dialog{kind: "settings", settings: &settingsState{next: m.cfg.Clone(), tab: tab}}
				for _, sz := range [][2]int{{80, 24}, {160, 48}} {
					m.width, m.height = sz[0], sz[1]
					view := m.View()
					assertViewSize(t, view, sz[0], sz[1])
					if mode == "NO_COLOR" && strings.Contains(view, "\x1b[") {
						t.Fatalf("NO_COLOR settings tab %d at %dx%d emitted ANSI escapes", tab, sz[0], sz[1])
					}
				}
			}
			m.dialog = nil
		})
	}
}
