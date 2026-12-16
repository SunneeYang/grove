package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
	corediff "grove/internal/core/diff"
	"grove/internal/core/model"
)

func autoDiffApp(t *testing.T, diffMode, filePath string) *app {
	t.Helper()
	cfg := config.Default()
	cfg.Roots = []string{"/fixtures"}
	cfg.UI.DiffMode = diffMode
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newApp(t.Context(), cfg, &groveapp.Services{}, nil, cfgPath)
	m.busy, m.toastTimer = "", nil
	m.active = repoRow{repo: &model.RepoSummary{Path: "/fixtures/repo", Name: "repo"}}
	m.focus = paneStage
	m.stage.mode, m.stage.focus, m.stage.flat = stageChanges, stageDiff, true
	m.stage.files = []model.FileChange{{Path: filePath, Status: "M", Additions: 1, Deletions: 1}}
	m.stage.fileCursor = 1
	return m
}

func longLinePatch() model.FileDiff {
	oldLine := "return computeLegacySplitLayout(terminalCols, fixedThreshold)"
	newLine := "return computeReadableDiffLayout(diffInnerWidth, gutterCols, minimapEnabled)"
	return model.FileDiff{
		Kind: model.DiffKindText,
		Hunks: []model.DiffHunk{{
			Header:   "@@ -10,1 +10,1 @@",
			Scope:    "func layoutDiff()",
			OldStart: 10, OldCount: 1, NewStart: 10, NewCount: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: 10, Text: oldLine},
				{Kind: model.DiffAddition, NewLine: 10, Text: newLine},
			},
		}},
	}
}

func TestAutoDiffModeByPaneWidth(t *testing.T) {
	const cjkPath = "配置/本地化/差异视图.go"
	cases := []struct {
		width          int
		wantDiffInnerW int
		wantSideCols   int
		wantSplit      bool
	}{
		{width: 100, wantDiffInnerW: 71, wantSideCols: 25, wantSplit: false},
		{width: 120, wantDiffInnerW: 58, wantSideCols: 19, wantSplit: false},
		{width: 144, wantDiffInnerW: 58, wantSideCols: 19, wantSplit: false},
		{width: 220, wantDiffInnerW: 121, wantSideCols: 50, wantSplit: true},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%dcols", tc.width), func(t *testing.T) {
			m := autoDiffApp(t, config.DiffAuto, cjkPath)
			v24SetPatch(m, longLinePatch())
			m.Update(tea.WindowSizeMsg{Width: tc.width, Height: 40})

			stageInner := m.layoutRects().panes[paneStage].inner()
			diffRect := m.stageRects(stageInner).diff
			if got := m.diffPaneInnerWidth(); got != diffRect.w || got != tc.wantDiffInnerW {
				t.Fatalf("width=%d: diffPaneInnerWidth=%d stageRects.diff.w=%d, want %d", tc.width, got, diffRect.w, tc.wantDiffInnerW)
			}
			if gotCols := splitSideCodeCols(diffRect.w); gotCols != tc.wantSideCols {
				t.Fatalf("width=%d: splitSideCodeCols(%d)=%d, want %d", tc.width, diffRect.w, gotCols, tc.wantSideCols)
			}
			if m.stage.split != tc.wantSplit {
				t.Fatalf("width=%d: split=%v, want %v", tc.width, m.stage.split, tc.wantSplit)
			}

			rendered := ansi.Strip(strings.Join(m.patchLines(diffRect.w, diffRect.h), "\n"))
			if !strings.Contains(rendered, "差异视图.go") {
				t.Fatalf("width=%d: CJK filename missing from diff header:\n%s", tc.width, rendered)
			}
			if !tc.wantSplit {
				// Unified mode must show far more than 19 cols of the added line (no 19-col split truncation).
				if !strings.Contains(rendered, "return computeReadableDiffLayout(diff") {
					t.Fatalf("width=%d: unified diff unexpectedly truncated long line:\n%s", tc.width, rendered)
				}
			} else {
				// Side-by-side mode renders both old and new lines across the split divider.
				if !strings.Contains(rendered, "computeLegacySplitLayout") || !strings.Contains(rendered, "computeReadableDiffLayout") {
					t.Fatalf("width=%d: side-by-side diff missing readable old/new code:\n%s", tc.width, rendered)
				}
			}

			// resetStage must share the same width-aware default.
			m.resetStage()
			if m.stage.split != tc.wantSplit {
				t.Fatalf("width=%d: resetStage split=%v, want %v", tc.width, m.stage.split, tc.wantSplit)
			}
		})
	}
}

func TestAutoDiffModeManualToggleAndSettingsOverride(t *testing.T) {
	m := autoDiffApp(t, config.DiffAuto, "配置/本地化/差异视图.go")
	v24SetPatch(m, longLinePatch())
	m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	if m.stage.split {
		t.Fatal("144-col auto mode should start unified")
	}

	// Set a diff search query so toggleSplit / setSplit must keep matches synced.
	m.stage.diffQuery = "compute"
	m.rebuildDiffMatches(false)
	if len(m.stage.diffMatches) == 0 {
		t.Fatal("expected diff search matches before toggle")
	}

	// Manual V toggle overrides width default and survives resize + resetStage.
	keys(t, m, "V")
	if !m.stage.split || !m.diffModeManual {
		t.Fatalf("V toggle failed: split=%v manual=%v", m.stage.split, m.diffModeManual)
	}
	if len(m.stage.diffMatches) == 0 {
		t.Fatal("V toggle did not rebuild diff search matches")
	}
	// Horizontal panning still works in split mode.
	keys(t, m, "right")
	if m.stage.horizontal != 8 {
		t.Fatalf("horizontal pan = %d, want 8", m.stage.horizontal)
	}
	keys(t, m, "^")
	if m.stage.horizontal != 0 {
		t.Fatalf("horizontal reset = %d, want 0", m.stage.horizontal)
	}

	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if !m.stage.split {
		t.Fatal("resize overrode manual V toggle")
	}
	m.resetStage()
	if !m.stage.split {
		t.Fatal("resetStage overrode manual V toggle")
	}

	// Explicit Settings diff_mode = "side_by_side" is respected at narrow widths.
	mExplicit := autoDiffApp(t, config.DiffSideBySide, "配置/本地化/差异视图.go")
	mExplicit.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if !mExplicit.stage.split {
		t.Fatal("explicit config diff_mode=side_by_side was overridden at 100 cols")
	}

	// Switching Settings to side_by_side at 144 cols applies immediately and persists across resize.
	mSettings := autoDiffApp(t, config.DiffAuto, "配置/本地化/差异视图.go")
	v24SetPatch(mSettings, longLinePatch())
	mSettings.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	if mSettings.stage.split {
		t.Fatal("expected unified at 144 cols before Settings change")
	}
	next := mSettings.cfg.Clone()
	next.UI.DiffMode = config.DiffSideBySide
	drain(t, mSettings, mSettings.saveConfig(next, "Saved"))
	if !mSettings.stage.split {
		t.Fatal("Settings diff_mode=side_by_side did not apply at 144 cols")
	}
	mSettings.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if !mSettings.stage.split {
		t.Fatal("resize overrode explicit Settings diff_mode=side_by_side")
	}

	// Switching Settings back to auto restores width-aware behavior.
	autoNext := mSettings.cfg.Clone()
	autoNext.UI.DiffMode = config.DiffAuto
	drain(t, mSettings, mSettings.saveConfig(autoNext, "Saved"))
	if mSettings.stage.split {
		t.Fatal("Settings diff_mode=auto did not restore unified at 100 cols")
	}
	mSettings.Update(tea.WindowSizeMsg{Width: 220, Height: 40})
	if !mSettings.stage.split {
		t.Fatal("Settings diff_mode=auto did not switch to side_by_side at 220 cols")
	}
}

func TestDiffHorizontalScrollClampTabsAndMouse(t *testing.T) {
	// 4-column tab stops in terminalText and tokenized renderDiffLine.
	for _, tc := range []struct{ in, want string }{
		{"ab\tc", "ab  c"},
		{"abcd\te", "abcd    e"},
		{"中\tx", "中  x"},
		{"\t\tx", "        x"},
	} {
		if got := terminalText(tc.in); got != tc.want {
			t.Fatalf("terminalText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	st := NewStyles()
	rendered := ansi.Strip(st.RenderDiffLine(model.DiffLine{
		Kind: model.DiffAddition, NewLine: 1, Text: "ab\tc",
		Tokens: []model.HighlightToken{{Text: "ab"}, {Text: "\t"}, {Text: "c"}},
	}, 40))
	if !strings.Contains(rendered, "+ ab  c") {
		t.Fatalf("tokenized tab stop mismatch: %q", rendered)
	}

	// Short lines clamp right-scroll to 0.
	m := autoDiffApp(t, config.DiffUnified, "short.go")
	m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	v24SetPatch(m, model.FileDiff{
		Kind:  model.DiffKindText,
		Hunks: []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: "short"}}}},
	})
	keys(t, m, "right", "right")
	if m.stage.horizontal != 0 {
		t.Fatalf("short line scrolled to %d, want 0", m.stage.horizontal)
	}

	// Long line clamps in both unified and split, and re-clamps on mode switch, resize, and file change.
	v24SetPatch(m, model.FileDiff{
		Kind:  model.DiffKindText,
		Hunks: []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: strings.Repeat("x", 120)}}}},
	})
	for range 30 {
		keys(t, m, "right")
	}
	maxUnified := m.maxDiffHorizontal()
	if maxUnified <= 0 || m.stage.horizontal != maxUnified {
		t.Fatalf("unified horizontal = %d, want clamped %d (>0)", m.stage.horizontal, maxUnified)
	}
	// Switch to split (narrower viewport -> larger max), scroll further, then switch back to unified -> clamps down.
	keys(t, m, "V")
	for range 30 {
		keys(t, m, "right")
	}
	maxSplit := m.maxDiffHorizontal()
	if maxSplit <= maxUnified || m.stage.horizontal != maxSplit {
		t.Fatalf("split horizontal = %d, want clamped %d (>%d)", m.stage.horizontal, maxSplit, maxUnified)
	}
	keys(t, m, "V")
	if m.stage.horizontal != maxUnified {
		t.Fatalf("switching split->unified did not clamp horizontal: got %d, want %d", m.stage.horizontal, maxUnified)
	}
	// Resize wider -> clamps down to 0 when whole line fits.
	m.Update(tea.WindowSizeMsg{Width: 260, Height: 40})
	if m.stage.horizontal != 0 {
		t.Fatalf("widening terminal did not clamp horizontal: got %d, want 0", m.stage.horizontal)
	}

	// Mouse WheelRight/WheelLeft and Shift+Wheel scroll horizontally over diff pane without moving vertical offset.
	m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
	mx, my := diffRect.x+diffRect.w/2, diffRect.y+diffRect.h/2
	m.Update(tea.MouseMsg{X: mx, Y: my, Button: tea.MouseButtonWheelRight, Action: tea.MouseActionPress})
	if m.stage.horizontal != 8 {
		t.Fatalf("WheelRight horizontal = %d, want 8", m.stage.horizontal)
	}
	m.Update(tea.MouseMsg{X: mx, Y: my, Button: tea.MouseButtonWheelDown, Shift: true, Action: tea.MouseActionPress})
	if m.stage.horizontal != 16 {
		t.Fatalf("Shift+WheelDown horizontal = %d, want 16", m.stage.horizontal)
	}
	m.Update(tea.MouseMsg{X: mx, Y: my, Button: tea.MouseButtonWheelLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: mx, Y: my, Button: tea.MouseButtonWheelUp, Shift: true, Action: tea.MouseActionPress})
	if m.stage.horizontal != 0 {
		t.Fatalf("WheelLeft + Shift+WheelUp horizontal = %d, want 0", m.stage.horizontal)
	}
	if m.stage.offset != 0 {
		t.Fatalf("horizontal wheel changed vertical offset to %d", m.stage.offset)
	}
	// File change resets horizontal offset.
	m.setDiffHorizontal(16)
	m.stage.resetPatch()
	if m.stage.horizontal != 0 {
		t.Fatalf("resetPatch left horizontal = %d, want 0", m.stage.horizontal)
	}
}

func TestDiffHorizontalScrollWideLinesPreviewAndMouse(t *testing.T) {
	// H1: 5- and 6-digit line numbers do not truncate tails in Unified or Split at max horizontal scroll.
	line174 := strings.Repeat("a", 169) + "_TAIL"
	for _, lineNo := range []int{9000, 10000, 110000} {
		for _, mode := range []string{config.DiffUnified, config.DiffSideBySide} {
			m := autoDiffApp(t, mode, "big.go")
			m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
			v24SetPatch(m, model.FileDiff{
				Kind: model.DiffKindText,
				Hunks: []model.DiffHunk{{
					Header:   fmt.Sprintf("@@ -%d,1 +%d,1 @@", lineNo, lineNo),
					OldStart: lineNo, OldCount: 1, NewStart: lineNo, NewCount: 1,
					Lines: []model.DiffLine{
						{Kind: model.DiffDeletion, OldLine: lineNo, Text: line174},
						{Kind: model.DiffAddition, NewLine: lineNo, Text: line174},
					},
				}},
			})
			m.setDiffHorizontal(1000)
			diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			var body []string
			for _, ln := range m.patchLines(diffRect.w, diffRect.h) {
				s := ansi.Strip(ln)
				if strings.Contains(s, "│ - ") || strings.Contains(s, "│ + ") {
					body = append(body, s)
				}
			}
			out := strings.Join(body, "\n")
			if strings.Count(out, "_TAIL") != 2 || strings.Contains(out, "…") {
				t.Fatalf("L%d mode=%s max=%d: tail truncated in output:\n%s", lineNo, mode, m.stage.horizontal, out)
			}
			t.Logf("TUI L%d mode=%s max=%d ok", lineNo, mode, m.stage.horizontal)
		}
	}

	// H1: odd and even window widths with double-width CJK keep END intact without ellipsis (Unified & Split left/right).
	cjkLine := strings.Repeat("中", 70) + "END"
	for _, width := range []int{143, 144, 145, 146, 147, 148} {
		for _, mode := range []string{config.DiffUnified, config.DiffSideBySide} {
			m := autoDiffApp(t, mode, "cjk.go")
			m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
			v24SetPatch(m, model.FileDiff{
				Kind: model.DiffKindText,
				Hunks: []model.DiffHunk{{
					Header:   "@@ -1,1 +1,1 @@",
					OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
					Lines: []model.DiffLine{
						{Kind: model.DiffDeletion, OldLine: 1, Text: cjkLine},
						{Kind: model.DiffAddition, NewLine: 1, Text: cjkLine},
					},
				}},
			})
			m.setDiffHorizontal(1000)
			diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			var body []string
			for _, ln := range m.patchLines(diffRect.w, diffRect.h) {
				s := ansi.Strip(ln)
				if strings.Contains(s, "中") || strings.Contains(s, "END") {
					body = append(body, s)
				}
			}
			joined := strings.Join(body, "\n")
			if strings.Count(joined, "END") != 2 || strings.Contains(joined, "…") {
				t.Fatalf("width=%d mode=%s max=%d: CJK tail truncated:\n%s", width, mode, m.stage.horizontal, joined)
			}
			if width <= 144 {
				t.Logf("TUI CJK width=%d mode=%s max=%d ok", width, mode, m.stage.horizontal)
			}
		}
	}

	// H1: odd horizontal offset straddling a double-width glyph pads 1 leading space and preserves SGR width/tail.
	st := NewStyles()
	straddle := st.renderDiffLine(model.DiffLine{
		Kind: model.DiffAddition, NewLine: 1, Text: "中中END",
		Tokens: []model.HighlightToken{{Text: "中中", ColorHex: "#ff0000"}, {Text: "END", ColorHex: "#00ff00"}},
	}, 20, 1, false)
	if plain := ansi.Strip(straddle); !strings.Contains(plain, "+  中END") {
		t.Fatalf("straddle offset=1 = %q, want '+  中END' (1-space pad after skipped glyph)", plain)
	}

	// H2: preview-to-filtered upgrade clamps horizontal offset when HideFormatting drops the long hunk.
	mPrev := autoDiffApp(t, config.DiffUnified, "fmt.go")
	mPrev.cfg.UI.HideFormatting = true
	mPrev.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	hunks := []model.DiffHunk{
		{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{
			{Kind: model.DiffAddition, NewLine: 1, Text: strings.Repeat("L", 220) + "_LONG"},
		}},
		{Header: "@@ -10,1 +10,1 @@", OldStart: 10, OldCount: 1, NewStart: 10, NewCount: 1, Lines: []model.DiffLine{
			{Kind: model.DiffAddition, NewLine: 10, Text: "short_visible"},
		}},
	}
	mPrev.stage.previewLoad.id = 7
	mPrev.stage.patchBusy = true
	mPrev.applyPatchPreview(patchPreviewMsg{id: 7, patch: model.FileDiff{Kind: model.DiffKindText, Path: "fmt.go", Hunks: hunks}})
	mPrev.setDiffHorizontal(1000)
	prevX := mPrev.stage.horizontal
	if prevX < 100 {
		t.Fatalf("preview horizontal = %d, expected >=100", prevX)
	}
	mPrev.applyPatch(patchMsg{id: 7, patch: model.FileDiff{
		Kind:      model.DiffKindText,
		Path:      "fmt.go",
		Hunks:     hunks,
		Structure: &model.StructuralDiff{Mode: "structural", FormattingHunks: []int{0}},
	}})
	if mPrev.stage.horizontal != 0 || mPrev.maxDiffHorizontal() != 0 {
		t.Fatalf("preview->filtered did not clamp: horizontal=%d max=%d", mPrev.stage.horizontal, mPrev.maxDiffHorizontal())
	}
	diffRect := mPrev.stageRects(mPrev.layoutRects().panes[paneStage].inner()).diff
	assertContains(t, ansi.Strip(strings.Join(mPrev.patchLines(diffRect.w, diffRect.h), "\n")), "short_visible")
	t.Logf("TUI preview->filtered clamp: %d -> %d", prevX, mPrev.stage.horizontal)

	// Low 2: grapheme-cluster Tab columns for ZWJ emoji, flags, combining marks, and multi-token lines.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"👩‍💻\tend", "👩‍💻  end"},
		{"🇺🇸\tend", "🇺🇸  end"},
		{"e\u0301\tend", "e\u0301   end"},
		{"a\r\nb", "a↵↵b"},
	} {
		if got := terminalText(tc.in); got != tc.want {
			t.Fatalf("terminalText(%q) = %q (w=%d), want %q (w=%d)", tc.in, got, ansi.StringWidth(got), tc.want, ansi.StringWidth(tc.want))
		}
	}
	tokLine := ansi.Strip(st.RenderDiffLine(model.DiffLine{
		Kind: model.DiffAddition, NewLine: 1, Text: "👩‍💻\tend",
		Tokens: []model.HighlightToken{{Text: "👩‍💻"}, {Text: "\t"}, {Text: "end"}},
	}, 40))
	if !strings.Contains(tokLine, "+ 👩‍💻  end") {
		t.Fatalf("multi-token ZWJ tab stop mismatch: %q", tokLine)
	}

	// Low 2: Shift+WheelDown outside the diff pane keeps vertical scrolling instead of scrolling diff horizontally.
	mMouse := autoDiffApp(t, config.DiffUnified, "f00.go")
	mMouse.stage.files = make([]model.FileChange, 40)
	for i := range mMouse.stage.files {
		mMouse.stage.files[i] = model.FileChange{Path: fmt.Sprintf("f%02d.go", i), Status: "M"}
	}
	mMouse.Update(tea.WindowSizeMsg{Width: 144, Height: 20})
	v24SetPatch(mMouse, model.FileDiff{
		Kind:  model.DiffKindText,
		Hunks: []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: line174}}}},
	})
	parts := mMouse.stageRects(mMouse.layoutRects().panes[paneStage].inner())
	mMouse.Update(tea.MouseMsg{X: parts.files.x + 1, Y: parts.files.y + 1, Button: tea.MouseButtonWheelDown, Shift: true, Action: tea.MouseActionPress})
	if mMouse.stage.horizontal != 0 {
		t.Fatalf("out-of-diff Shift+WheelDown scrolled diff horizontally to %d", mMouse.stage.horizontal)
	}
	if mMouse.viewports[viewportFiles].start == 0 {
		t.Fatalf("out-of-diff Shift+WheelDown did not scroll file list vertically: %+v", mMouse.viewports[viewportFiles])
	}
	t.Logf("TUI out-of-diff Shift+WheelDown: fileStart=%d horizontal=%d", mMouse.viewports[viewportFiles].start, mMouse.stage.horizontal)
}

func TestDiffHorizontalScrollWordDiffGraphemesAndInvalidUTF8(t *testing.T) {
	st := NewStyles()
	tail := strings.Repeat("z", 130) + "END"
	pairs := []struct {
		name, old, next string
		oldHead         string
		newHead         string
		splitCheck      string
	}{
		{"zwj_tab", "👨‍💻\t" + tail, "👩‍💻\t" + tail, "👨", "👩", "👨\x1b"},
		{"zwj_notab", "👨‍💻" + tail, "👩‍💻" + tail, "👨", "👩", "👨\x1b"},
		{"flag_tab", "🇺🇸\t" + tail, "🇺🇦\t" + tail, "🇺🇸", "🇺🇦", "🇺\x1b"},
		{"flag_notab", "🇺🇸" + tail, "🇺🇦" + tail, "🇺🇸", "🇺🇦", "🇺\x1b"},
	}
	for _, tc := range pairs {
		fd := model.FileDiff{
			Kind: model.DiffKindText,
			Path: "emoji.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: tc.old},
					{Kind: model.DiffAddition, NewLine: 1, Text: tc.next},
				},
			}},
		}
		corediff.ComputeWordDiff(&fd)
		if len(fd.Hunks[0].Lines[0].Tokens) == 0 || len(fd.Hunks[0].Lines[1].Tokens) == 0 {
			t.Fatalf("%s: ComputeWordDiff did not populate tokens", tc.name)
		}
		// Rendered unclipped width must match whole-line terminalText width and never split ANSI inside a cluster.
		for _, ln := range fd.Hunks[0].Lines {
			raw := st.renderDiffLine(ln, 0, 0, false)
			if strings.Contains(raw, tc.splitCheck) || strings.Contains(raw, "\x1b[0m\u200d") {
				t.Fatalf("%s: ANSI escape split grapheme cluster: %q", tc.name, raw)
			}
			gotW := ansi.StringWidth(raw)
			wantW := 14 + ansi.StringWidth(terminalText(ln.Text))
			if gotW != wantW {
				t.Fatalf("%s: rendered width = %d, want %d", tc.name, gotW, wantW)
			}
			coalesced := coalesceTokensByGrapheme(ln.Tokens)
			if len(coalesced) == 0 || !coalesced[0].Changed {
				t.Fatalf("%s: lost Changed highlight on leading cluster: %+v", tc.name, coalesced)
			}
		}
		for _, mode := range []string{config.DiffUnified, config.DiffSideBySide} {
			m := autoDiffApp(t, mode, "emoji.go")
			m.Update(tea.WindowSizeMsg{Width: 144, Height: 38})
			v24SetPatch(m, fd)
			m.setDiffHorizontal(1000)
			diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			var body []string
			for _, ln := range m.patchLines(diffRect.w, diffRect.h) {
				plain := ansi.Strip(ln)
				if strings.Contains(plain, "│ - ") || strings.Contains(plain, "│ + ") {
					body = append(body, plain)
				}
			}
			out := strings.Join(body, "\n")
			if strings.Count(out, "END") != 2 || strings.Contains(out, "…") {
				t.Fatalf("%s mode=%s max=%d: END clipped:\n%s", tc.name, mode, m.stage.horizontal, out)
			}
			t.Logf("TUI worddiff %s mode=%s max=%d endCount=%d ok", tc.name, mode, m.stage.horizontal, strings.Count(out, "END"))
		}
	}

	// Low 2: invalid UTF-8 bytes are replaced per byte before grapheme segmentation so output is valid and col == width.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"a\xff\tz", "a\ufffd  z"},
		{"ab\x80z", "ab\ufffdz"},
		{"\xff\xfe", "\ufffd\ufffd"},
		{"a\xff\u0301\tz", "a\ufffd\u0301  z"},
		{"\x80\x81\u0301b", "\ufffd\ufffd\u0301b"},
	} {
		got, col := terminalTextAt(tc.in, 0)
		w := ansi.StringWidth(got)
		if !utf8.ValidString(got) || got != tc.want || col != w {
			t.Fatalf("terminalTextAt(%q) = (%q, col=%d, w=%d, valid=%v), want %q", tc.in, got, col, w, utf8.ValidString(got), tc.want)
		}
		t.Logf("TUI invalid UTF-8 %q -> valid=true col=%d w=%d", tc.in, col, w)
	}

	tokInvalid := model.DiffLine{
		Kind: model.DiffAddition, NewLine: 1, Text: "a\xff\u0301\tz",
		Tokens: []model.HighlightToken{
			{Text: "a\xff", Changed: false},
			{Text: "\u0301\tz", Changed: true},
		},
	}
	rendered := st.renderDiffLine(tokInvalid, 0, 0, false)
	if !utf8.ValidString(rendered) {
		t.Fatalf("rendered tokenized invalid UTF-8 line failed utf8.ValidString: %q", rendered)
	}
	if gotW, wantW := ansi.StringWidth(rendered), 14+ansi.StringWidth(terminalText(tokInvalid.Text)); gotW != wantW {
		t.Fatalf("rendered tokenized invalid UTF-8 width = %d, want %d", gotW, wantW)
	}
	plainInvalid := st.renderDiffLine(model.DiffLine{Kind: model.DiffAddition, NewLine: 1, Text: "ab\x80z"}, 0, 0, false)
	if !utf8.ValidString(plainInvalid) {
		t.Fatalf("rendered plain invalid UTF-8 line failed utf8.ValidString: %q", plainInvalid)
	}
}
