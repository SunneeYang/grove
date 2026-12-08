package main

import (
	"fmt"
	"strings"

	"grove/internal/core/model"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Adaptive TrueColor palette harmonized with DESIGN_VISUAL.md §3 & §6.1.
var (
	tuiAccent         = lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#2EC4B6"}
	tuiTextPrimary    = lipgloss.AdaptiveColor{Light: "#18191B", Dark: "#ECEEF2"}
	tuiTextSecondary  = lipgloss.AdaptiveColor{Light: "#4E525A", Dark: "#A6ACB8"}
	tuiTextMuted      = lipgloss.AdaptiveColor{Light: "#7A808A", Dark: "#6E7480"}
	tuiSelectedBg     = lipgloss.AdaptiveColor{Light: "#E6F4F2", Dark: "#1E2E2E"}
	tuiBorderSubtle   = lipgloss.AdaptiveColor{Light: "#D4D4D8", Dark: "#32353C"}
	tuiAdded          = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	tuiAddedBg        = lipgloss.AdaptiveColor{Light: "#EAF7EE", Dark: "#17291E"}
	tuiRemoved        = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"}
	tuiRemovedBg      = lipgloss.AdaptiveColor{Light: "#FDEEEF", Dark: "#2D181B"}
	tuiModified       = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#E3A02B"}
	tuiUntracked      = lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#8B949E"}
	tuiRenamed        = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C4B5FD"}
	tuiWorktree       = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C4B5FD"}
	tuiAhead          = lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#38BDF8"}
	tuiBehind         = lipgloss.AdaptiveColor{Light: "#C2410C", Dark: "#FB923C"}
	tuiHealthOK       = lipgloss.AdaptiveColor{Light: "#16A34A", Dark: "#34D399"}
	tuiHealthWarn     = lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"}
	tuiHealthErr      = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	tuiSurfaceBar     = lipgloss.AdaptiveColor{Light: "#F3F5F7", Dark: "#1C2026"}
	tuiHunkHeaderText = lipgloss.AdaptiveColor{Light: "#57606A", Dark: "#8B949E"}

	// Chroma syntax token colors matching DESIGN_VISUAL.md §3.3.
	tuiSynKeyword     = lipgloss.AdaptiveColor{Light: "#9F1D5C", Dark: "#F472B6"}
	tuiSynString      = lipgloss.AdaptiveColor{Light: "#0A5C36", Dark: "#86EFAC"}
	tuiSynComment     = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#6B7280"}
	tuiSynType        = lipgloss.AdaptiveColor{Light: "#0550AE", Dark: "#7DD3FC"}
	tuiSynFunction    = lipgloss.AdaptiveColor{Light: "#6639BA", Dark: "#C4B5FD"}
	tuiSynNumber      = lipgloss.AdaptiveColor{Light: "#9A3412", Dark: "#FDBA74"}
	tuiSynOperator    = lipgloss.AdaptiveColor{Light: "#24292F", Dark: "#CBD5E1"}
	tuiSynPunctuation = lipgloss.AdaptiveColor{Light: "#57606A", Dark: "#8B949E"}
	tuiSynAttribute   = lipgloss.AdaptiveColor{Light: "#0E7490", Dark: "#5EEAD4"}
	tuiSynPlain       = lipgloss.AdaptiveColor{Light: "#18191B", Dark: "#E6EDF3"}
)

// Unicode-safe glyphs (no Nerd Font required).
const (
	GlyphHealthOK    = "●"
	GlyphHealthWarn  = "▲"
	GlyphHealthErr   = "✕"
	GlyphFoldOpen    = "▾"
	GlyphFoldClosed  = "▸"
	GlyphSelectBar   = "▌"
	GlyphRailBranch  = "├─"
	GlyphRailLast    = "└─"
	GlyphPaneDivider = "│"
	GlyphAhead       = "↑"
	GlyphBehind      = "↓"
)

// Styles holds Grove's harmonized Lipgloss styles for TUI and CLI rendering.
type Styles struct {
	// Header & Group Tabs
	Brand             lipgloss.Style
	TabInactive       lipgloss.Style
	HeaderMeta        lipgloss.Style
	FilterBadge       lipgloss.Style
	HeaderRule        lipgloss.Style
	PaneDivider       lipgloss.Style
	PaneDividerActive lipgloss.Style

	// Repo & Worktree Rows
	RepoRow          lipgloss.Style
	RowSpace         lipgloss.Style
	GroupHeader      lipgloss.Style
	SelectionBar     lipgloss.Style
	SelectionBarDim  lipgloss.Style
	FoldGlyph        lipgloss.Style
	GraftRail        lipgloss.Style
	RepoName         lipgloss.Style
	Branch           lipgloss.Style
	BranchDetached   lipgloss.Style
	StagedCount      lipgloss.Style
	UnstagedCount    lipgloss.Style
	UntrackedCount   lipgloss.Style
	Ahead            lipgloss.Style
	Behind           lipgloss.Style
	WorktreeBadge    lipgloss.Style
	WorktreeMerged   lipgloss.Style
	WorktreePrunable lipgloss.Style

	// Health
	HealthOK   lipgloss.Style
	HealthWarn lipgloss.Style
	HealthErr  lipgloss.Style

	// Diff Pane
	DiffHeaderActive lipgloss.Style
	DiffFileBar      lipgloss.Style
	DiffHunkHeader   lipgloss.Style
	DiffHunkRange    lipgloss.Style
	DiffGutter       lipgloss.Style
	DiffGutterRule   lipgloss.Style
	DiffContextLine  lipgloss.Style
	DiffAddSign      lipgloss.Style
	DiffDelSign      lipgloss.Style

	// Modal & Footer
	ModalRule   lipgloss.Style
	CheckOn     lipgloss.Style
	CheckOff    lipgloss.Style
	KeyHintKey  lipgloss.Style
	KeyHintDesc lipgloss.Style
	KeyHintSep  lipgloss.Style
	Muted       lipgloss.Style
}

// NewStyles constructs the default adaptive Lipgloss stylesheet.
func NewStyles() Styles {
	return Styles{
		Brand:             lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		TabInactive:       lipgloss.NewStyle().Foreground(tuiTextSecondary),
		HeaderMeta:        lipgloss.NewStyle().Foreground(tuiTextSecondary),
		FilterBadge:       lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		HeaderRule:        lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		PaneDivider:       lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		PaneDividerActive: lipgloss.NewStyle().Foreground(tuiAccent),

		RepoRow:          lipgloss.NewStyle().Foreground(tuiTextPrimary),
		RowSpace:         lipgloss.NewStyle(),
		GroupHeader:      lipgloss.NewStyle().Bold(true).Foreground(tuiTextSecondary),
		SelectionBar:     lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		SelectionBarDim:  lipgloss.NewStyle().Foreground(tuiTextMuted),
		FoldGlyph:        lipgloss.NewStyle().Foreground(tuiTextMuted),
		GraftRail:        lipgloss.NewStyle().Foreground(tuiTextMuted),
		RepoName:         lipgloss.NewStyle().Foreground(tuiTextPrimary).Bold(true),
		Branch:           lipgloss.NewStyle().Foreground(tuiTextSecondary),
		BranchDetached:   lipgloss.NewStyle().Foreground(tuiModified),
		StagedCount:      lipgloss.NewStyle().Foreground(tuiAdded),
		UnstagedCount:    lipgloss.NewStyle().Foreground(tuiModified),
		UntrackedCount:   lipgloss.NewStyle().Foreground(tuiUntracked),
		Ahead:            lipgloss.NewStyle().Foreground(tuiAhead),
		Behind:           lipgloss.NewStyle().Foreground(tuiBehind),
		WorktreeBadge:    lipgloss.NewStyle().Foreground(tuiWorktree),
		WorktreeMerged:   lipgloss.NewStyle().Foreground(tuiHealthOK),
		WorktreePrunable: lipgloss.NewStyle().Foreground(tuiHealthWarn),

		HealthOK:   lipgloss.NewStyle().Foreground(tuiHealthOK),
		HealthWarn: lipgloss.NewStyle().Foreground(tuiHealthWarn),
		HealthErr:  lipgloss.NewStyle().Foreground(tuiHealthErr),

		DiffHeaderActive: lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		DiffFileBar:      lipgloss.NewStyle().Background(tuiSurfaceBar).Foreground(tuiTextPrimary),
		DiffHunkHeader:   lipgloss.NewStyle().Background(tuiSurfaceBar).Foreground(tuiHunkHeaderText),
		DiffHunkRange:    lipgloss.NewStyle().Background(tuiSurfaceBar).Foreground(tuiAccent),
		DiffGutter:       lipgloss.NewStyle().Foreground(tuiTextMuted),
		DiffGutterRule:   lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		DiffContextLine:  lipgloss.NewStyle().Foreground(tuiSynPlain),
		DiffAddSign:      lipgloss.NewStyle().Foreground(tuiAdded).Bold(true),
		DiffDelSign:      lipgloss.NewStyle().Foreground(tuiRemoved).Bold(true),

		ModalRule:   lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		CheckOn:     lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		CheckOff:    lipgloss.NewStyle().Foreground(tuiTextMuted),
		KeyHintKey:  lipgloss.NewStyle().Bold(true).Foreground(tuiTextPrimary),
		KeyHintDesc: lipgloss.NewStyle().Foreground(tuiTextMuted),
		KeyHintSep:  lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		Muted:       lipgloss.NewStyle().Foreground(tuiTextMuted),
	}
}

// WithRowBg returns a copy of Styles with row-level styles painted onto bg so
// inner ANSI resets never break full-width selection highlights.
func (s Styles) WithRowBg(bg lipgloss.AdaptiveColor) Styles {
	s.RepoRow = s.RepoRow.Background(bg)
	s.RowSpace = s.RowSpace.Background(bg)
	s.GroupHeader = s.GroupHeader.Background(bg)
	s.SelectionBar = s.SelectionBar.Background(bg)
	s.SelectionBarDim = s.SelectionBarDim.Background(bg)
	s.FoldGlyph = s.FoldGlyph.Background(bg)
	s.GraftRail = s.GraftRail.Background(bg)
	s.RepoName = s.RepoName.Background(bg)
	s.Branch = s.Branch.Background(bg)
	s.BranchDetached = s.BranchDetached.Background(bg)
	s.StagedCount = s.StagedCount.Background(bg)
	s.UnstagedCount = s.UnstagedCount.Background(bg)
	s.UntrackedCount = s.UntrackedCount.Background(bg)
	s.Ahead = s.Ahead.Background(bg)
	s.Behind = s.Behind.Background(bg)
	s.WorktreeBadge = s.WorktreeBadge.Background(bg)
	s.WorktreeMerged = s.WorktreeMerged.Background(bg)
	s.WorktreePrunable = s.WorktreePrunable.Background(bg)
	s.HealthOK = s.HealthOK.Background(bg)
	s.HealthWarn = s.HealthWarn.Background(bg)
	s.HealthErr = s.HealthErr.Background(bg)
	s.CheckOn = s.CheckOn.Background(bg)
	s.CheckOff = s.CheckOff.Background(bg)
	s.Muted = s.Muted.Background(bg)
	return s
}

// RenderHealthDot returns a styled health glyph (● / ▲ / ✕).
func (s Styles) RenderHealthDot(status model.HealthStatus) string {
	switch status {
	case model.HealthOK:
		return s.HealthOK.Render(GlyphHealthOK)
	case model.HealthWarn:
		return s.HealthWarn.Render(GlyphHealthWarn)
	case model.HealthError:
		return s.HealthErr.Render(GlyphHealthErr)
	default:
		return s.Muted.Render(GlyphHealthOK)
	}
}

// RenderGitStatus formats non-zero staged/unstaged/untracked counters ("S2 U1 ?1").
func (s Styles) RenderGitStatus(staged, unstaged, untracked int) string {
	parts := make([]string, 0, 3)
	if staged > 0 {
		parts = append(parts, s.StagedCount.Render(fmt.Sprintf("S%d", staged)))
	}
	if unstaged > 0 {
		parts = append(parts, s.UnstagedCount.Render(fmt.Sprintf("U%d", unstaged)))
	}
	if untracked > 0 {
		parts = append(parts, s.UntrackedCount.Render(fmt.Sprintf("?%d", untracked)))
	}
	return strings.Join(parts, s.RowSpace.Render(" "))
}

// RenderFileStatus styles a single-letter git file status (A/M/D/R/?).
func (s Styles) RenderFileStatus(code string) string {
	c := strings.ToUpper(strings.TrimSpace(terminalText(code)))
	if c == "" {
		c = "?"
	}
	if len(c) > 1 {
		c = c[:1]
	}
	st := s.RowSpace.Bold(true)
	switch c {
	case "A":
		return st.Foreground(tuiAdded).Render(c)
	case "M":
		return st.Foreground(tuiModified).Render(c)
	case "D", "U":
		return st.Foreground(tuiRemoved).Render(c)
	case "R", "C":
		return st.Foreground(tuiRenamed).Render(c)
	default:
		return st.Foreground(tuiUntracked).Render(c)
	}
}

// RenderAheadBehind formats non-zero upstream ahead/behind counts ("↑2 ↓1").
func (s Styles) RenderAheadBehind(ahead, behind int) string {
	parts := make([]string, 0, 2)
	if ahead > 0 {
		parts = append(parts, s.Ahead.Render(fmt.Sprintf("%s%d", GlyphAhead, ahead)))
	}
	if behind > 0 {
		parts = append(parts, s.Behind.Render(fmt.Sprintf("%s%d", GlyphBehind, behind)))
	}
	return strings.Join(parts, s.RowSpace.Render(" "))
}

// RenderWorktreeBadge formats the worktree counter pill when count > 1.
func (s Styles) RenderWorktreeBadge(count int) string {
	if count <= 1 {
		return ""
	}
	return s.WorktreeBadge.Render(fmt.Sprintf("%dwt", count))
}

// RenderWorktreeRail renders the tree connector glyph (├─ or └─).
func (s Styles) RenderWorktreeRail(isLast bool) string {
	if isLast {
		return s.GraftRail.Render(GlyphRailLast)
	}
	return s.GraftRail.Render(GlyphRailBranch)
}

// SyntaxColor maps Chroma token type strings or normalized categories to Lipgloss colors.
func (s Styles) SyntaxColor(tokenType string) lipgloss.AdaptiveColor {
	k := strings.ToLower(strings.TrimSpace(tokenType))
	switch {
	case k == "":
		return tuiSynPlain
	case k == "keywordconstant" || k == "number" || strings.HasPrefix(k, "literalnumber"):
		return tuiSynNumber
	case k == "keywordpseudo" || k == "type" ||
		strings.HasPrefix(k, "nameclass") ||
		strings.HasPrefix(k, "namenamespace") ||
		strings.HasPrefix(k, "namebuiltin"):
		return tuiSynType
	case k == "keyword" || strings.HasPrefix(k, "keyword"):
		return tuiSynKeyword
	case k == "string" || strings.HasPrefix(k, "literalstring"):
		return tuiSynString
	case k == "comment" || strings.HasPrefix(k, "comment"):
		return tuiSynComment
	case k == "function" || strings.HasPrefix(k, "namefunction") || strings.HasPrefix(k, "namedecorator"):
		return tuiSynFunction
	case k == "operator" || strings.HasPrefix(k, "operator"):
		return tuiSynOperator
	case k == "punctuation" || strings.HasPrefix(k, "punctuation"):
		return tuiSynPunctuation
	case k == "attribute" ||
		strings.HasPrefix(k, "nameattribute") ||
		strings.HasPrefix(k, "nametag") ||
		strings.HasPrefix(k, "nameproperty"):
		return tuiSynAttribute
	default:
		return tuiSynPlain
	}
}

// RenderDiffLine renders a diff line with aligned 4-digit gutters, subtle gutter
// rule, +/- sign, and Chroma-colored token runs over the appropriate line tint.
func (s Styles) RenderDiffLine(line model.DiffLine, width int) string {
	return s.renderDiffLine(line, width, 0, false)
}

func (s Styles) renderDiffLine(line model.DiffLine, width, horizontal int, singleGutter bool) string {
	if line.Kind == model.DiffMeta {
		text := terminalText(line.Text)
		if width > 0 {
			text = ansi.Truncate(text, width, "…")
		}
		var out string
		if strings.HasPrefix(text, "@@") {
			if end := strings.Index(text[2:], "@@"); end >= 0 {
				split := end + 4
				out = s.DiffHunkRange.Render(text[:split]) + s.DiffHunkHeader.Render(text[split:])
			}
		}
		if out == "" {
			out = s.DiffHunkHeader.Render(text)
		}
		if width > 0 {
			if pad := width - lipgloss.Width(out); pad > 0 {
				out += s.DiffHunkHeader.Render(strings.Repeat(" ", pad))
			}
		}
		return out
	}

	oldNum := "    "
	if line.OldLine > 0 {
		oldNum = fmt.Sprintf("%4d", line.OldLine)
	}
	newNum := "    "
	if line.NewLine > 0 {
		newNum = fmt.Sprintf("%4d", line.NewLine)
	}

	var bg *lipgloss.AdaptiveColor
	sign := " "
	signStyle := s.DiffGutter
	switch line.Kind {
	case model.DiffAddition:
		bg = &tuiAddedBg
		sign = "+"
		signStyle = s.DiffAddSign
	case model.DiffDeletion:
		bg = &tuiRemovedBg
		sign = "-"
		signStyle = s.DiffDelSign
	}

	gutterSt := s.DiffGutter
	ruleSt := s.DiffGutterRule
	fillSt := lipgloss.NewStyle()
	if bg != nil {
		gutterSt = gutterSt.Background(*bg)
		ruleSt = ruleSt.Background(*bg)
		signStyle = signStyle.Background(*bg)
		fillSt = fillSt.Background(*bg)
	}

	var b strings.Builder
	nums := oldNum + " " + newNum
	if singleGutter {
		nums = oldNum
		if line.NewLine > 0 {
			nums = newNum
		}
	}
	b.WriteString(gutterSt.Render(nums))
	b.WriteString(ruleSt.Render(" " + GlyphPaneDivider))
	b.WriteString(signStyle.Render(" " + sign + " "))

	var code strings.Builder
	if len(line.Tokens) > 0 {
		for _, tok := range line.Tokens {
			tokSt := lipgloss.NewStyle().Foreground(s.SyntaxColor(tok.Type))
			if strings.HasPrefix(strings.ToLower(tok.Type), "comment") {
				tokSt = tokSt.Italic(true)
			}
			if bg != nil {
				tokSt = tokSt.Background(*bg)
			}
			code.WriteString(tokSt.Render(terminalText(tok.Text)))
		}
	} else {
		codeSt := s.DiffContextLine
		if bg != nil {
			codeSt = codeSt.Background(*bg)
		}
		code.WriteString(codeSt.Render(terminalText(line.Text)))
	}

	prefix := b.String()
	codeStr := code.String()
	if horizontal > 0 {
		codeStr = ansi.TruncateLeft(codeStr, horizontal, "")
	}
	if width > 0 {
		codeMax := width - lipgloss.Width(prefix)
		if codeMax <= 0 {
			return ansi.Truncate(prefix, width, "")
		}
		if lipgloss.Width(codeStr) > codeMax {
			codeStr = ansi.Truncate(codeStr, codeMax, fillSt.Foreground(tuiTextMuted).Render("…"))
		}
	}

	out := prefix + codeStr
	if width > 0 {
		if pad := width - lipgloss.Width(out); pad > 0 {
			out += fillSt.Render(strings.Repeat(" ", pad))
		}
	}
	return out
}

// RenderKeyHint renders a footer keybinding pair ("j/k" bold + "move" muted).
func (s Styles) RenderKeyHint(key, desc string) string {
	return s.KeyHintKey.Render(key) + " " + s.KeyHintDesc.Render(desc)
}

// FormatBytes formats a byte count into a compact human-readable string (e.g. "8.2 GB").
func FormatBytes(b int64) string {
	if b < 0 {
		return "-" + FormatBytes(-b)
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	suffixes := [...]string{"KB", "MB", "GB", "TB", "PB"}
	return fmt.Sprintf("%.1f %s", float64(b)/float64(div), suffixes[exp])
}

var (
	tuiSelectedBgDim = adaptive("#F1F1EE", "#22252A")
	tuiTagFg         = adaptive("#4338CA", "#A5B4FC")
	tuiTagBg         = adaptive("#E0E7FF", "#252746")
	tuiCompareBg     = adaptive("#E6F4F2", "#1B2D30")
	tuiCompareBFg    = adaptive("#6D28D9", "#C4B5FD")
	tuiCompareBBg    = adaptive("#EDE9FE", "#2B2142")
	tuiConflictFg    = adaptive("#92400E", "#FCD34D")
	tuiConflictBg    = adaptive("#FEF3C7", "#38260E")
)

func adaptive(light, dark string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: light, Dark: dark}
}

type LaneStyle struct {
	Rail, PillFg, PillBg, ActiveFg, ActiveBg lipgloss.AdaptiveColor
}

var laneStyles = []LaneStyle{
	{adaptive("#C27803", "#E5A033"), adaptive("#8A4F00", "#F6C667"), adaptive("#FEF3C7", "#332612"), adaptive("#5C3400", "#FFF3D6"), adaptive("#FDE68A", "#4D3510")},
	{adaptive("#C25E00", "#D88A4B"), adaptive("#9A4300", "#F0B27A"), adaptive("#FFEDD5", "#2F2116"), adaptive("#662B00", "#FFEAD6"), adaptive("#FED7AA", "#472D16")},
	{adaptive("#DC2626", "#E5534B"), adaptive("#B91C1C", "#FF8A82"), adaptive("#FEE2E2", "#331818"), adaptive("#7F1D1D", "#FFE4E2"), adaptive("#FECACA", "#4D1D1B")},
	{adaptive("#15803D", "#3FB950"), adaptive("#166534", "#74E082"), adaptive("#DCFCE7", "#162C1B"), adaptive("#14532D", "#DCFCE7"), adaptive("#BBF7D0", "#1C3D23")},
	{adaptive("#0284C7", "#3B9EFF"), adaptive("#0369A1", "#7CC4FF"), adaptive("#E0F2FE", "#152638"), adaptive("#0C4A6E", "#E0F2FE"), adaptive("#BAE6FD", "#1B3857")},
	{adaptive("#DB2777", "#E05D97"), adaptive("#9D174D", "#F792BE"), adaptive("#FCE7F3", "#321926"), adaptive("#701A43", "#FCE7F3"), adaptive("#FBCFE8", "#4A1F36")},
	{adaptive("#7C3AED", "#A371F7"), adaptive("#6D28D9", "#C7A6FF"), adaptive("#F3E8FF", "#261C38"), adaptive("#4C1D95", "#F3E8FF"), adaptive("#DDD6FE", "#382657")},
	{adaptive("#0F766E", "#2EC4B6"), adaptive("#115E59", "#6DE3D7"), adaptive("#CCFBF1", "#132B29"), adaptive("#134E4A", "#CCFBF1"), adaptive("#99F6E4", "#183F3C")},
}

func renderPaneFrame(titleLeft, titleRight, bottomRight string, lines []string, w, h int, focused bool) string {
	border := tuiBorderSubtle
	if focused {
		border = tuiAccent
	}
	return renderFrame(titleLeft, titleRight, bottomRight, lines, w, h, border)
}

func paneTitleStyle(focused bool) lipgloss.Style {
	if focused {
		return lipgloss.NewStyle().Foreground(tuiTextPrimary).Bold(true)
	}
	return lipgloss.NewStyle().Foreground(tuiTextSecondary)
}

// Title segments arrive styled so each segment owns its own ANSI reset.
func renderFrame(titleLeft, titleRight, bottomRight string, lines []string, w, h int, color lipgloss.AdaptiveColor) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	if w < 4 || h < 2 {
		return strings.Join(fillLines(lines, w, h), "\n")
	}
	b := lipgloss.RoundedBorder()
	border := lipgloss.NewStyle().Foreground(color)
	left, right := "", ""
	if titleLeft != "" {
		left = " " + clip(titleLeft, w-6) + " "
	}
	if titleRight != "" {
		right = " " + titleRight + " "
	}
	if lipgloss.Width(left+right) > w-5 {
		if ansi.Strip(titleRight) == "[ZOOM]" && w >= 18 {
			left = " " + clip(titleLeft, w-7-lipgloss.Width(right)) + " "
		} else {
			right = ""
		}
	}
	top := border.Render(b.TopLeft+b.Top) + left + border.Render(strings.Repeat(b.Top, max(0, w-4-lipgloss.Width(left+right)))) + right + border.Render(b.Top+b.TopRight)
	out := make([]string, 0, h)
	out = append(out, clip(top, w))
	for i := 0; i < h-2; i++ {
		text := ""
		if i < len(lines) {
			text = lines[i]
		}
		l, r := b.Left, b.Right
		if plain := ansi.Strip(text); len(plain) == (w-2)*len("─") && strings.Trim(plain, "─") == "" {
			l, r = "├", "┤"
		}
		out = append(out, border.Render(l)+fitStyled(text, w-2, lipgloss.NewStyle())+border.Render(r))
	}
	bottom := ""
	if bottomRight != "" && w > 12 {
		bottom = " " + lipgloss.NewStyle().Foreground(tuiTextMuted).Render(clip(bottomRight, w-8)) + " "
	}
	out = append(out, border.Render(b.BottomLeft+strings.Repeat(b.Bottom, max(0, w-3-lipgloss.Width(bottom))))+bottom+border.Render(b.Bottom+b.BottomRight))
	return strings.Join(out, "\n")
}

func (s Styles) renderGraphRow(c model.CommitItem, w, lanes int, selected, focused bool, tag string, compare bool) string {
	if w <= 0 {
		return ""
	}
	rs, marker := rowStyle(s, selected, focused)
	if tag != "" {
		rs = s.WithRowBg(tuiCompareBg)
		st := rs.SelectionBar
		if tag == "[B]" {
			st = st.Foreground(tuiCompareBFg)
		}
		marker = st.Render("▌") + rs.RowSpace.Render(" ")
	}
	if compare {
		st := rs.SelectionBar.Background(tuiSelectedBg)
		if tag == "[B]" {
			st = st.Foreground(tuiCompareBFg).Background(tuiCompareBBg)
		}
		if tag == "" {
			marker += rs.RowSpace.Render("   ")
		} else {
			marker += st.Render(tag)
		}
		marker += rs.RowSpace.Render(" ")
	}
	right := rs.Muted.Render(fit(terminalText(c.ShortHash), 7))
	sep := rs.RowSpace.Render(" ")
	if w >= 72 {
		right += sep + rs.Muted.Render(fit(relativeDate(c.Date), 7))
	}
	if w >= 96 {
		right = rs.Branch.Render(fit(terminalText(c.Author), 12)) + sep + right
	}
	gw := min(max(4, lanes*2), max(8, w*28/100))
	graph, color := renderGraphCells(c.Graph, gw, rs.RowSpace)
	left := marker + graph + sep
	budget := max(0, w-lipgloss.Width(right)-lipgloss.Width(left)-1)
	badges := rs.refBadges(c.Refs, color, max(0, budget*55/100))
	subject := rs.RepoRow.Render(terminalText(c.Subject))
	if c.HasBody {
		subject += rs.Muted.Render(" ↩")
	}
	return alignStyled(left+badges+subject, right, w, rs.RowSpace)
}

func renderGraphCells(row *model.CommitGraphRow, w int, bg lipgloss.Style) (string, int) {
	if row == nil {
		return bg.Render(strings.Repeat(" ", w)), 0
	}
	const (
		up    = 1
		down  = 2
		left  = 4
		right = 8
	)
	type cell struct{ bits, color int }
	cells := make([]cell, w)
	draw := func(col, bits, color int) {
		if col < 0 || col >= w {
			return
		}
		cells[col].bits |= bits
		cells[col].color = color
	}
	edge := func(e model.GraphEdge, incoming bool) {
		a, b := e.FromLane*2, e.ToLane*2
		if a == b {
			draw(a, up|down, e.Color)
			return
		}
		start, end := min(a, b), max(a, b)
		for i := max(0, start+1); i < min(w, end); i++ {
			draw(i, left|right, e.Color)
		}
		atA, atB := right, left
		if a > b {
			atA, atB = left, right
		}
		if incoming {
			atA |= up
		} else {
			atB |= down
		}
		draw(a, atA, e.Color)
		draw(b, atB, e.Color)
	}
	for _, e := range row.Passing {
		edge(e, false)
	}
	for _, e := range row.Incoming {
		edge(e, true)
	}
	for _, e := range row.Outgoing {
		edge(e, false)
	}
	glyphs := [16]string{" ", "│", "│", "│", "─", "╯", "╮", "┤", "─", "╰", "╭", "├", "─", "┴", "┬", "┼"}
	var out strings.Builder
	for i, c := range cells {
		glyph := glyphs[c.bits]
		if i == row.Lane*2 {
			glyph, c.color = "●", row.Color
			if row.IsHead {
				glyph = "◎"
			} else if row.IsMerge {
				glyph = "○"
			}
		}
		if i == w-1 && row.Lane*2 >= w {
			out.WriteString(bg.Foreground(tuiTextMuted).Render("…"))
			continue
		}
		out.WriteString(bg.Foreground(laneStyles[c.color%len(laneStyles)].Rail).Render(glyph))
	}
	return out.String(), row.Color
}

func (s Styles) refBadges(refs []string, color, budget int) string {
	lane := laneStyles[color%len(laneStyles)]
	total := 0
	for _, ref := range refs {
		if !strings.HasSuffix(ref, "/HEAD") {
			total++
		}
	}
	var out strings.Builder
	shown := 0
	for _, ref := range refs {
		if strings.HasSuffix(ref, "/HEAD") {
			continue
		}
		if shown == 3 {
			break
		}
		labelWidth := budget - 3 // Opening bracket, closing bracket, and trailing space.
		if hidden := total - shown - 1; hidden > 0 {
			labelWidth -= len(fmt.Sprintf("+%d ", hidden))
		}
		if labelWidth < 1 {
			break
		}
		fg, bg := lane.PillFg, lane.PillBg
		bold := false
		switch {
		case strings.HasPrefix(ref, "HEAD -> "):
			ref = "✓ " + strings.TrimPrefix(ref, "HEAD -> ")
			fg, bg, bold = lane.ActiveFg, lane.ActiveBg, true
		case ref == "HEAD":
			ref = "◎ HEAD"
			fg, bg, bold = lane.ActiveFg, lane.ActiveBg, true
		case strings.HasPrefix(ref, "tag: "):
			ref = "◇ " + strings.TrimPrefix(ref, "tag: ")
			fg, bg = tuiTagFg, tuiTagBg
		}
		st := lipgloss.NewStyle().Foreground(fg).Background(bg).Bold(bold)
		badge := "[" + clip(terminalText(ref), labelWidth) + "]"
		out.WriteString(st.Render(badge) + s.RowSpace.Render(" "))
		budget -= lipgloss.Width(badge) + 1
		shown++
	}
	if hidden := total - shown; hidden > 0 {
		counter := fmt.Sprintf("+%d ", hidden)
		if len(counter) <= budget {
			out.WriteString(s.Muted.Render(counter))
		}
	}
	return out.String()
}

func splitDiffLines(lines []model.DiffLine) [][2]model.DiffLine {
	var rows [][2]model.DiffLine
	for i := 0; i < len(lines); {
		line := lines[i]
		if line.Kind != model.DiffDeletion && line.Kind != model.DiffAddition {
			rows = append(rows, [2]model.DiffLine{line, line})
			i++
			continue
		}
		var old, new []model.DiffLine
		for i < len(lines) {
			switch lines[i].Kind {
			case model.DiffDeletion:
				old = append(old, lines[i])
			case model.DiffAddition:
				new = append(new, lines[i])
			default:
				goto aligned
			}
			i++
		}
	aligned:
		for j := 0; j < max(len(old), len(new)); j++ {
			var pair [2]model.DiffLine
			if j < len(old) {
				pair[0] = old[j]
			}
			if j < len(new) {
				pair[1] = new[j]
			}
			rows = append(rows, pair)
		}
	}
	return rows
}

type splitRow struct {
	header string
	pair   [2]model.DiffLine
	hunk   int
}

func prepareSplitDiff(hunks []model.DiffHunk) ([]splitRow, []int) {
	var rows []splitRow
	var marks []int
	for i, h := range hunks {
		marks = append(marks, len(rows))
		rows = append(rows, splitRow{header: h.Header, hunk: i})
		for _, pair := range splitDiffLines(h.Lines) {
			rows = append(rows, splitRow{pair: pair})
		}
	}
	return rows, marks
}

func (s Styles) renderSplitDiff(rows []splitRow, w, h, offset, horizontal, activeHunk int) []string {
	if w < 3 || h < 1 {
		return nil
	}
	leftW := (w - 1) / 2
	rightW := w - 1 - leftW
	start := min(offset, max(0, len(rows)-h))
	var out []string
	for _, r := range rows[start:min(start+h, len(rows))] {
		if r.header != "" {
			rs := s
			if r.hunk != activeHunk {
				rs.DiffHunkRange = rs.DiffHunkHeader
			}
			out = append(out, rs.RenderDiffLine(model.DiffLine{Kind: model.DiffMeta, Text: r.header}, w))
			continue
		}
		left, right := r.pair[0], r.pair[1]
		left.NewLine, right.OldLine = 0, 0
		out = append(out, s.renderSplitCell(left, leftW, horizontal)+s.PaneDivider.Render("│")+s.renderSplitCell(right, rightW, horizontal))
	}
	return out
}

func (s Styles) renderSplitCell(line model.DiffLine, w, horizontal int) string {
	if line.Kind == "" {
		return strings.Repeat(" ", max(0, w))
	}
	return s.renderDiffLine(line, w, horizontal, true)
}

func (s Styles) renderLFSCard(old, new *model.LFSPointer, downloaded bool, w, h int) []string {
	if w <= 0 || h <= 0 {
		return nil
	}
	status := s.HealthWarn.Render("○ Pointer only")
	if downloaded {
		status = s.HealthOK.Render("● Downloaded")
	}
	size, oid := pointerLabel(old)
	if new != nil {
		newSize, newOID := pointerLabel(new)
		if old != nil {
			delta := new.SizeBytes - old.SizeBytes
			sign := ""
			if delta > 0 {
				sign = "+"
			}
			size, oid = size+" → "+newSize+" ("+sign+FormatBytes(delta)+")", oid+" → "+newOID
		} else {
			size, oid = newSize, newOID
		}
	}
	lines := []string{" Size   " + size, " OID    " + oid, " " + status, " [Enter] Pull LFS File · [L] Manage LFS · [w] Show Raw Pointer"}
	title := "Git LFS Pointer [LFS]"
	if h < 4 {
		return []string{clip(" ◈ "+title+" · "+status, w), clip(" "+size, w)}[:min(h, 2)]
	}
	return strings.Split(renderPaneFrame(paneTitleStyle(false).Render(title), "", "", lines, min(w, 76), min(h, len(lines)+2), false), "\n")
}

func pointerLabel(p *model.LFSPointer) (string, string) {
	if p == nil {
		return "–", "–"
	}
	id := terminalText(p.OID)
	if len(id) > 12 {
		id = id[:12] + "…"
	}
	return FormatBytes(p.SizeBytes), "sha256:" + id
}
