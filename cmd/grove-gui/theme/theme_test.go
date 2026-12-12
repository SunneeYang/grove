package theme

import (
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/style"
)

func TestMetricsForFontSize(t *testing.T) {
	for _, tt := range []struct {
		u, mono                                                         int
		repo, worktree, explorer, commit, ref, file, diff, hunk, search float32
	}{
		{10, 10, 24, 20, 20, 22, 16, 20, 18, 26, 22},
		{10, 20, 24, 20, 20, 22, 16, 20, 32, 40, 22},
		{12, 12, 28, 24, 22, 24, 18, 24, 20, 28, 24},
		{16, 16, 36, 32, 30, 32, 26, 32, 26, 34, 32},
		{18, 10, 40, 36, 34, 36, 30, 36, 18, 38, 36},
		{18, 20, 40, 36, 34, 36, 30, 36, 32, 40, 36},
	} {
		t.Run(fmt.Sprintf("%d/%d", tt.u, tt.mono), func(t *testing.T) {
			m := MetricsForFontSize(tt.u, tt.mono)
			if m.FontBodySm != float32(tt.u) || m.FontCaption != float32(tt.u-1) ||
				m.FontBody != float32(tt.u+1) || m.FontModalTitle != float32(tt.u+3) ||
				m.FontMono != float32(tt.mono) || m.FontMonoMeta != float32(tt.mono-1) {
				t.Fatalf("type scale = %+v", m)
			}
			for _, row := range []struct {
				name                  string
				height, want, minimum float32
			}{
				{"repo", m.RepoRowHeight, tt.repo, m.FontBody + 8},
				{"worktree", m.WorktreeRowHeight, tt.worktree, m.FontBodySm + 6},
				{"explorer", m.ExplorerRowHeight, tt.explorer, m.FontBodySm + 6},
				{"commit", m.CommitRowHeight, tt.commit, m.RefPillHeight + 6},
				{"pill", m.RefPillHeight, tt.ref, m.FontCaption + 5},
				{"file", m.FileRowHeight, tt.file, m.FontBodySm + 6},
				{"diff", m.DiffLineHeight, tt.diff, m.FontMono + 8},
				{"hunk", m.HunkHeaderHeight, tt.hunk, max(m.DiffLineHeight+8, m.SearchHeight+2)},
				{"search", m.SearchHeight, tt.search, m.FontBodySm + 6},
				{"toolbar", m.ToolbarHeight, max(48, 52+float32(tt.u-12)*2), m.ToolbarIconSize + m.FontCaption + 18},
			} {
				if row.height != row.want || row.height < row.minimum {
					t.Errorf("%s row = %.1f, want %.1f with minimum %.1f", row.name, row.height, row.want, row.minimum)
				}
			}
			if m.ToolbarCapsuleHeight < m.FontBodySm+14 || m.ToolbarCapsuleHeight >= m.ToolbarHeight-6 {
				t.Errorf("toolbar capsule = %.1f out of range for toolbar %.1f / font %.1f", m.ToolbarCapsuleHeight, m.ToolbarHeight, m.FontBodySm)
			}
			paired := MetricsForFontSize(tt.u, tt.u)
			if m.HashColWidth != paired.HashColWidth || m.DateColWidth != paired.DateColWidth ||
				m.AuthorColWidth != float32(math.Ceil(float64(115*tt.u)/12)) {
				t.Errorf("history columns must track UI size: %+v", m)
			}
			if Light().UIThemeFor(m).FontSize != m.FontBody || m.SubHeaderHeight != m.SearchHeight+8 && m.SubHeaderHeight != 32 {
				t.Fatalf("scaled theme or subheader = %+v", m)
			}
		})
	}
	if got := MetricsForFontSize(1, 99); got.UISize != 10 || got.MonoSize != 20 {
		t.Fatalf("clamped sizes = %d/%d", got.UISize, got.MonoSize)
	}
	if MetricsForFontSize(0, 0) != DefaultMetrics() {
		t.Fatal("zero-value sizes should use the configured defaults")
	}
}

func relativeLuminance(c style.Color) float64 {
	ch := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}

func contrastRatio(fg, bg style.Color) float64 {
	l1 := relativeLuminance(fg)
	l2 := relativeLuminance(bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestPalettesContrastAndAppearance(t *testing.T) {
	if ForAppearance(false).Dark {
		t.Fatal("ForAppearance(false) returned dark palette")
	}
	if !ForAppearance(true).Dark {
		t.Fatal("ForAppearance(true) returned light palette")
	}

	for _, tc := range []struct {
		name string
		p    Palette
	}{
		{"light", Light()},
		{"dark", Dark()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ratio := contrastRatio(tc.p.TextPrimary, tc.p.BgCanvas); ratio < 10.0 {
				t.Errorf("TextPrimary/BgCanvas contrast %.2f < 10.0", ratio)
			}
			if ratio := contrastRatio(tc.p.TextSecondary, tc.p.BgCanvas); ratio < 4.5 {
				t.Errorf("TextSecondary/BgCanvas contrast %.2f < 4.5 (WCAG AA)", ratio)
			}
			if ratio := contrastRatio(tc.p.AccentText, tc.p.AccentFill); ratio < 4.5 {
				t.Errorf("AccentText/AccentFill contrast %.2f < 4.5 (WCAG AA)", ratio)
			}
			// Settings & remote-host semantic tokens must maintain WCAG AA contrast.
			if ratio := contrastRatio(tc.p.TextPrimary, tc.p.BgCard); ratio < 10.0 {
				t.Errorf("TextPrimary/BgCard contrast %.2f < 10.0", ratio)
			}
			if ratio := contrastRatio(tc.p.TextSecondary, tc.p.BgSettingsRail); ratio < 4.5 {
				t.Errorf("TextSecondary/BgSettingsRail contrast %.2f < 4.5", ratio)
			}
			remoteChipBg := tc.p.HostRemoteSubtle.Over(tc.p.BgToolbar)
			if ratio := contrastRatio(tc.p.HostRemote, remoteChipBg); ratio < 4.5 {
				t.Errorf("HostRemote/HostRemoteSubtle contrast %.2f < 4.5 (WCAG AA)", ratio)
			}
			if tc.p.BgSettingsCanvas == (style.Color{}) || tc.p.BgInset == (style.Color{}) {
				t.Errorf("settings surface tokens must be non-zero")
			}
			// Syntax tokens must remain legible on top of AddedBg and RemovedBg.
			addCanvas := tc.p.AddedBg.Over(tc.p.BgCanvas)
			remCanvas := tc.p.RemovedBg.Over(tc.p.BgCanvas)
			for _, tok := range []string{"Keyword", "LiteralString", "NameClass", "NameFunction", "LiteralNumber", "Text"} {
				col := tc.p.SyntaxColor(tok)
				if r := contrastRatio(col, addCanvas); r < 4.0 {
					t.Errorf("syntax %q on AddedBg contrast %.2f < 4.0", tok, r)
				}
				if r := contrastRatio(col, remCanvas); r < 4.0 {
					t.Errorf("syntax %q on RemovedBg contrast %.2f < 4.0", tok, r)
				}
			}

			uiTheme := tc.p.UITheme()
			if uiTheme.Dark != tc.p.Dark {
				t.Errorf("UITheme.Dark=%v want %v", uiTheme.Dark, tc.p.Dark)
			}
			if uiTheme.Background != tc.p.BgCanvas {
				t.Errorf("UITheme.Background mismatch")
			}
		})
	}
}

func TestSyntaxColorMapping(t *testing.T) {
	p := Dark()
	cases := map[string]style.Color{
		"Keyword":            p.SynKeyword,
		"KeywordDeclaration": p.SynKeyword,
		"KeywordConstant":    p.SynNumber,
		"KeywordPseudo":      p.SynType,
		"LiteralString":      p.SynString,
		"LiteralStringChar":  p.SynString,
		"CommentSingle":      p.SynComment,
		"CommentMultiline":   p.SynComment,
		"NameClass":          p.SynType,
		"NameBuiltin":        p.SynType,
		"NameFunction":       p.SynFunction,
		"NameDecorator":      p.SynFunction,
		"LiteralNumberFloat": p.SynNumber,
		"OperatorWord":       p.SynOperator,
		"Punctuation":        p.SynPunctuation,
		"NameAttribute":      p.SynAttribute,
		"NameVariable":       p.SynPlain,
		"":                   p.SynPlain,
	}
	for tok, want := range cases {
		if got := p.SyntaxColor(tok); got != want {
			t.Errorf("SyntaxColor(%q) = %v, want %v", tok, got, want)
		}
		col, italic := p.SyntaxStyle(tok)
		if col != want || italic != p.SyntaxItalic(tok) {
			t.Errorf("SyntaxStyle(%q) = (%v, %t), want (%v, %t)", tok, col, italic, want, p.SyntaxItalic(tok))
		}
	}
	if col, italic := p.SyntaxStyle("  commentSingle  "); col != p.SynComment || !italic {
		t.Errorf("SyntaxStyle(trimmed mixed case) = (%v, %t)", col, italic)
	}
	if !p.SyntaxItalic("CommentSingle") || p.SyntaxItalic("Keyword") {
		t.Errorf("SyntaxItalic mismatch")
	}
}

func BenchmarkSyntaxStyle(b *testing.B) {
	p := Dark()
	tokens := []string{
		"Keyword", "KeywordDeclaration", "KeywordConstant", "KeywordPseudo",
		"LiteralString", "CommentSingle", "NameClass", "NameFunction",
		"LiteralNumberInteger", "Operator", "Punctuation", "NameAttribute",
		"NameVariable", "Text", "",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sinkColor style.Color
	var sinkItalic bool
	for i := range b.N {
		sinkColor, sinkItalic = p.SyntaxStyle(tokens[i%len(tokens)])
	}
	_, _ = sinkColor, sinkItalic
}

func TestCommitGraphLanePalette(t *testing.T) {
	for _, tc := range []struct {
		p    Palette
		want [8]string
	}{
		{Light(), [8]string{"#428F85", "#5E83A2", "#A27E4E", "#8C77A3", "#6D926E", "#A5767D", "#73849D", "#6E909B"}},
		{Dark(), [8]string{"#279E95", "#729AB9", "#B49468", "#A190B5", "#789C80", "#AE8083", "#8294AD", "#799EAA"}},
	} {
		p := tc.p
		selected := p.BgSelected.Over(p.BgCanvas)
		for i, hex := range tc.want {
			lane := p.GraphLaneColors[i]
			if lane.Stroke != style.Hex(hex) || p.GraphLanes[i] != lane.Stroke {
				t.Errorf("dark=%v lane %d: got %v, want %s", p.Dark, i, lane.Stroke, hex)
			}
			for _, canvas := range []style.Color{p.BgCanvas, selected} {
				if ratio := contrastRatio(lane.Stroke, canvas); ratio < 3 {
					t.Errorf("dark=%v lane %d rail contrast %.2f < 3", p.Dark, i, ratio)
				}
				if ratio := contrastRatio(lane.PillText, lane.PillBg.Over(canvas)); ratio < 4.5 {
					t.Errorf("dark=%v lane %d pill contrast %.2f < 4.5", p.Dark, i, ratio)
				}
				if ratio := contrastRatio(lane.ActiveText, lane.ActiveBg.Over(canvas)); ratio < 4.5 {
					t.Errorf("dark=%v lane %d current branch contrast %.2f < 4.5", p.Dark, i, ratio)
				}
			}
		}
		for _, canvas := range []style.Color{p.BgCanvas, selected} {
			if ratio := contrastRatio(p.TagBadge, p.TagBadgeBg.Over(canvas)); ratio < 4.5 {
				t.Errorf("dark=%v tag pill contrast %.2f < 4.5", p.Dark, ratio)
			}
		}
		if ratio := contrastRatio(p.TextPrimary, p.FileSelectedBg.Over(p.BgPane)); ratio < 4.5 {
			t.Errorf("dark=%v selected file contrast %.2f < 4.5", p.Dark, ratio)
		}
	}
}
