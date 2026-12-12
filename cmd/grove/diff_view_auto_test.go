package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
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
