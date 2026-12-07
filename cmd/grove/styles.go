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
	tuiRenamed        = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#A78BFA"}
	tuiWorktree       = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C4B5FD"}
	tuiAhead          = lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#38BDF8"}
	tuiBehind         = lipgloss.AdaptiveColor{Light: "#C2410C", Dark: "#FB923C"}
	tuiHealthOK       = lipgloss.AdaptiveColor{Light: "#16A34A", Dark: "#34D399"}
	tuiHealthWarn     = lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"}
	tuiHealthErr      = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	tuiHunkHeaderBg   = lipgloss.AdaptiveColor{Light: "#F3F5F7", Dark: "#1C2026"}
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
	TabActive         lipgloss.Style
	TabInactive       lipgloss.Style
	HeaderMeta        lipgloss.Style
	FilterBadge       lipgloss.Style
	HeaderRule        lipgloss.Style
	PaneDivider       lipgloss.Style
	PaneDividerActive lipgloss.Style

	// Repo & Worktree Rows
	RepoRow          lipgloss.Style
	RepoRowSelected  lipgloss.Style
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
	DiffHeader       lipgloss.Style
	DiffHeaderActive lipgloss.Style
	DiffFileBar      lipgloss.Style
	DiffHunkHeader   lipgloss.Style
	DiffHunkRange    lipgloss.Style
	DiffGutter       lipgloss.Style
	DiffGutterRule   lipgloss.Style
	DiffAddLine      lipgloss.Style
	DiffDelLine      lipgloss.Style
	DiffContextLine  lipgloss.Style
	DiffAddSign      lipgloss.Style
	DiffDelSign      lipgloss.Style
	DiffNotice       lipgloss.Style

	// Modal & Footer
	ModalFrame  lipgloss.Style
	ModalTitle  lipgloss.Style
	ModalRule   lipgloss.Style
	CheckOn     lipgloss.Style
	CheckOff    lipgloss.Style
	FooterBar   lipgloss.Style
	KeyHintKey  lipgloss.Style
	KeyHintDesc lipgloss.Style
	KeyHintSep  lipgloss.Style
	Muted       lipgloss.Style
}

// NewStyles constructs the default adaptive Lipgloss stylesheet.
func NewStyles() Styles {
	return Styles{
		Brand:             lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		TabActive:         lipgloss.NewStyle().Bold(true).Foreground(tuiAccent).Background(tuiSelectedBg).Padding(0, 1),
		TabInactive:       lipgloss.NewStyle().Foreground(tuiTextSecondary),
		HeaderMeta:        lipgloss.NewStyle().Foreground(tuiTextSecondary),
		FilterBadge:       lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		HeaderRule:        lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		PaneDivider:       lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		PaneDividerActive: lipgloss.NewStyle().Foreground(tuiAccent),

		RepoRow:          lipgloss.NewStyle().Foreground(tuiTextPrimary),
		RepoRowSelected:  lipgloss.NewStyle().Background(tuiSelectedBg).Foreground(tuiTextPrimary),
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

		DiffHeader:       lipgloss.NewStyle().Bold(true).Foreground(tuiTextSecondary),
		DiffHeaderActive: lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		DiffFileBar:      lipgloss.NewStyle().Background(tuiHunkHeaderBg).Foreground(tuiTextPrimary),
		DiffHunkHeader:   lipgloss.NewStyle().Background(tuiHunkHeaderBg).Foreground(tuiHunkHeaderText),
		DiffHunkRange:    lipgloss.NewStyle().Background(tuiHunkHeaderBg).Foreground(tuiAccent),
		DiffGutter:       lipgloss.NewStyle().Foreground(tuiTextMuted),
		DiffGutterRule:   lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		DiffAddLine:      lipgloss.NewStyle().Background(tuiAddedBg).Foreground(tuiSynPlain),
		DiffDelLine:      lipgloss.NewStyle().Background(tuiRemovedBg).Foreground(tuiSynPlain),
		DiffContextLine:  lipgloss.NewStyle().Foreground(tuiSynPlain),
		DiffAddSign:      lipgloss.NewStyle().Foreground(tuiAdded).Bold(true),
		DiffDelSign:      lipgloss.NewStyle().Foreground(tuiRemoved).Bold(true),
		DiffNotice:       lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(tuiBorderSubtle).Padding(0, 1).Foreground(tuiTextSecondary),

		ModalFrame: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(tuiAccent).
			Padding(0, 2),
		ModalTitle:  lipgloss.NewStyle().Bold(true).Foreground(tuiTextPrimary),
		ModalRule:   lipgloss.NewStyle().Foreground(tuiBorderSubtle),
		CheckOn:     lipgloss.NewStyle().Bold(true).Foreground(tuiAccent),
		CheckOff:    lipgloss.NewStyle().Foreground(tuiTextMuted),
		FooterBar:   lipgloss.NewStyle().Foreground(tuiTextMuted),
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
	c := strings.ToUpper(strings.TrimSpace(code))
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
	case "D":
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
	if line.Kind == model.DiffMeta {
		text := line.Text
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
	b.WriteString(gutterSt.Render(oldNum + " " + newNum))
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
			code.WriteString(tokSt.Render(tok.Text))
		}
	} else {
		codeSt := s.DiffContextLine
		if bg != nil {
			codeSt = codeSt.Background(*bg)
		}
		code.WriteString(codeSt.Render(line.Text))
	}

	prefix := b.String()
	codeStr := code.String()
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
