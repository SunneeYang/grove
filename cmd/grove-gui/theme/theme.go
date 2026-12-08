package theme

import (
	"math"
	"strings"

	"grove/internal/config"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type Metrics struct {
	UISize, MonoSize                                                                                   int
	FontCaption, FontBodySm, FontBody, FontModalTitle, FontMono, FontMonoMeta                          float32
	RepoRowHeight, WorktreeRowHeight, ExplorerRowHeight, CommitRowHeight, RefPillHeight, FileRowHeight float32
	DiffLineHeight, HunkHeaderHeight, SearchHeight, SubHeaderHeight, InspectorBarHeight                float32
	DiffCharWidth, GutterColWidth, AuthorColWidth, HashColWidth, DateColWidth                          float32
}

type TypeScale = Metrics

func MetricsForFontSize(uiSize, monoSize int) Metrics {
	if uiSize == 0 {
		uiSize = 12
	}
	if monoSize == 0 {
		monoSize = 12
	}
	uiSize, monoSize = max(10, min(uiSize, 18)), max(10, min(monoSize, 20))
	u, mono := float32(uiSize), float32(monoSize)
	step := (u - 12) * 2
	caption, meta := u-1, mono-1
	commit, search := max(22, 24+step), max(22, 24+step)
	line := float32(math.Round(float64(mono + 8 + max(0, (mono-12)*0.5))))
	ceil := func(v float32) float32 { return float32(math.Ceil(float64(v))) }
	return Metrics{
		UISize: uiSize, MonoSize: monoSize,
		FontCaption: caption, FontBodySm: u, FontBody: u + 1, FontModalTitle: u + 3,
		FontMono: mono, FontMonoMeta: meta,
		RepoRowHeight: max(24, 28+step), WorktreeRowHeight: max(20, 24+step),
		ExplorerRowHeight: max(20, 22+step), CommitRowHeight: commit, RefPillHeight: max(16, commit-6),
		FileRowHeight: max(20, 24+step), DiffLineHeight: line, HunkHeaderHeight: max(24, line+8, search+2),
		SearchHeight: search, SubHeaderHeight: max(32, search+8), InspectorBarHeight: max(28, commit+4),
		DiffCharWidth: mono * 0.62, GutterColWidth: max(40, ceil(meta*3.9)),
		AuthorColWidth: ceil(115 * u / 12),
		HashColWidth:   max(66, ceil(caption*6)), DateColWidth: max(128, ceil(caption*11.6)),
	}
}

func DefaultMetrics() Metrics { return MetricsForFontSize(12, 12) }

// Layout, row height, radius, and typography tokens from DESIGN_VISUAL.md.
const (
	DefaultWindowWidth  = 1440
	DefaultWindowHeight = 840
	MinWindowWidth      = 960
	MinWindowHeight     = 600

	WorkspaceWidth                   = config.WorkspaceDefaultWidth
	WorkspaceMinWidth                = config.WorkspaceMinWidth
	WorkspaceMaxWidth                = config.WorkspaceMaxWidth
	RepoNavWidth                     = config.RepoNavDefaultWidth
	RepoNavMinWidth                  = config.RepoNavMinWidth
	RepoNavMaxWidth                  = config.RepoNavMaxWidth
	MainStageMinWidth        float32 = 500
	ChangesDefaultWidth              = config.ChangesDefaultWidth
	ChangesMinWidth                  = config.ChangesMinWidth
	ChangesMaxWidth                  = config.ChangesMaxWidth
	DiffMinWidth             float32 = 300
	HistoryTopDefaultPct             = config.HistoryTopDefaultPct
	HistoryTopMinPct                 = config.HistoryTopMinPct
	HistoryTopMaxPct                 = config.HistoryTopMaxPct
	HistoryMinHeight         float32 = 170
	HistoryBottomMinHeight   float32 = 180
	HistoryFilesDefaultWidth         = config.CommitFilesDefaultWidth
	HistoryFilesMinWidth             = config.CommitFilesMinWidth
	HistoryFilesMaxWidth             = config.CommitFilesMaxWidth
	HistoryDiffMinWidth      float32 = 300
	CommitGraphRowHeight     float32 = 24
	CommitGraphLanePitch     float32 = 13
	CommitGraphMinWidth      float32 = 40
	CommitGraphMaxWidth      float32 = 196
	InspectorTabBarHeight    float32 = 28
	CommitSummaryBarHeight   float32 = 28
	FileTreeIndentStep       float32 = 14
	ConflictBannerHeight     float32 = 36
	ToolbarHeight            float32 = 36
	SubHeaderHeight          float32 = 32
	GroupHeaderHeight        float32 = 24
	RepoRowHeight            float32 = 28
	WorktreeRowHeight        float32 = 24
	FileRowHeight            float32 = 24
	HunkHeaderHeight         float32 = 28
	DiffLineHeight           float32 = 20

	RadiusSm    float32 = 4
	RadiusMd    float32 = 6
	RadiusLg    float32 = 10
	RadiusModal float32 = 12

	FontSizeModalTitle float32 = 15
	FontSizeBody       float32 = 13
	FontSizeBodySm     float32 = 12.5
	FontSizeCode       float32 = 12
	FontSizeCaption    float32 = 11

	FontMono = "SF Mono, JetBrains Mono, Menlo, monospace"
)

// Palette holds Grove's calibrated Light or Dark color tokens for MyGo Native UI.
type Palette struct {
	Dark bool
	Metrics

	// Surfaces
	BgCanvas           style.Color
	BgSidebar          style.Color
	BgPane             style.Color
	BgElevated         style.Color
	BgControl          style.Color
	BgHover            style.Color
	BgPressed          style.Color
	BgSelected         style.Color
	BgSelectedInactive style.Color
	BgInput            style.Color
	BgToolbar          style.Color
	ToastBg            style.Color
	ToastText          style.Color
	Backdrop           style.Color

	// Borders
	BorderHairline style.Color
	BorderFocus    style.Color
	BorderStrong   style.Color

	// Text
	TextPrimary   style.Color
	TextSecondary style.Color
	TextMuted     style.Color
	TextInverse   style.Color

	// Semantic & Git
	Accent                                    style.Color
	AccentFill                                style.Color
	AccentHover                               style.Color
	AccentPressed                             style.Color
	AccentSubtle                              style.Color
	CompareBg, CompareBadgeB, CompareBadgeBBg style.Color
	Selection                                 style.Color
	Added                                     style.Color
	AddedBg                                   style.Color
	AddedWordBg                               style.Color
	Removed                                   style.Color
	RemovedBg                                 style.Color
	RemovedWordBg                             style.Color
	Modified                                  style.Color
	Untracked                                 style.Color
	Renamed                                   style.Color
	Ahead                                     style.Color
	Behind                                    style.Color
	HealthOK                                  style.Color
	HealthWarn                                style.Color
	HealthErr                                 style.Color
	WorktreeBadge                             style.Color
	WorktreeBadgeBg                           style.Color
	StagedBadge                               style.Color
	StagedBadgeBg                             style.Color
	HunkHeaderBg                              style.Color
	HunkHeaderText                            style.Color
	Danger                                    style.Color
	DangerBg                                  style.Color
	GraphLanes                                [8]style.Color
	GraphLaneColors                           [8]LaneColor
	TagBadge                                  style.Color
	TagBadgeBg                                style.Color
	TagBadgeBorder                            style.Color
	FolderIcon                                style.Color
	FileSelectedBg                            style.Color
	BannerWarnBg                              style.Color
	BannerWarnBorder                          style.Color
	BannerWarnText                            style.Color
	BehindBg                                  style.Color

	// Syntax Highlighting (Chroma categories)
	SynKeyword     style.Color
	SynString      style.Color
	SynComment     style.Color
	SynType        style.Color
	SynFunction    style.Color
	SynNumber      style.Color
	SynOperator    style.Color
	SynPunctuation style.Color
	SynAttribute   style.Color
	SynPlain       style.Color
}

type LaneColor struct {
	Stroke, PillBg, PillBorder, PillText, ActiveBg, ActiveBorder, ActiveText style.Color
}

func laneColor(stroke, bg, border, text, activeBg, activeBorder, activeText string) LaneColor {
	return LaneColor{
		Stroke: style.Hex(stroke), PillBg: style.Hex(bg), PillBorder: style.Hex(border), PillText: style.Hex(text),
		ActiveBg: style.Hex(activeBg), ActiveBorder: style.Hex(activeBorder), ActiveText: style.Hex(activeText),
	}
}

func withGraphStrokes(p Palette) Palette {
	for i, lane := range p.GraphLaneColors {
		p.GraphLanes[i] = lane.Stroke
	}
	return p
}

var lightPalette = withGraphStrokes(Palette{
	Dark: false,

	BgCanvas:           style.Hex("#FFFFFF"),
	BgSidebar:          style.Hex("#F2F2EF"),
	BgPane:             style.Hex("#F7F7F5"),
	BgElevated:         style.Hex("#FFFFFF"),
	BgControl:          style.Hex("#ECECE8"),
	BgHover:            style.RGBA(24, 24, 27, 0.05),
	BgPressed:          style.RGBA(24, 24, 27, 0.09),
	BgSelected:         style.RGBA(15, 118, 110, 0.11),
	BgSelectedInactive: style.RGBA(24, 24, 27, 0.07),
	BgInput:            style.Hex("#EDEDEA"),
	BgToolbar:          style.Hex("#F2F2EF"),
	ToastBg:            style.Hex("#1C1E22"),
	ToastText:          style.Hex("#F4F5F7"),
	Backdrop:           style.RGBA(15, 17, 21, 0.28),

	BorderHairline: style.RGBA(24, 24, 27, 0.09),
	BorderFocus:    style.RGBA(15, 118, 110, 0.55),
	BorderStrong:   style.RGBA(24, 24, 27, 0.16),

	TextPrimary:   style.Hex("#18191B"),
	TextSecondary: style.Hex("#4E525A"),
	TextMuted:     style.Hex("#7A808A"),
	TextInverse:   style.Hex("#FFFFFF"),

	Accent:          style.Hex("#0F766E"),
	AccentFill:      style.Hex("#0F766E"),
	AccentHover:     style.Hex("#0D645D"),
	AccentPressed:   style.Hex("#0A524C"),
	AccentSubtle:    style.RGBA(15, 118, 110, 0.11),
	CompareBg:       style.RGBA(15, 118, 110, 0.14),
	CompareBadgeB:   style.Hex("#6D28D9"),
	CompareBadgeBBg: style.RGBA(109, 40, 217, 0.12),
	Selection:       style.RGBA(15, 118, 110, 0.22),
	Added:           style.Hex("#1A7F37"),
	AddedBg:         style.RGBA(26, 127, 55, 0.10),
	AddedWordBg:     style.RGBA(26, 127, 55, 0.24),
	Removed:         style.Hex("#CF222E"),
	RemovedBg:       style.RGBA(207, 34, 46, 0.09),
	RemovedWordBg:   style.RGBA(207, 34, 46, 0.22),
	Modified:        style.Hex("#B45309"),
	Untracked:       style.Hex("#6B7280"),
	Renamed:         style.Hex("#6D28D9"),
	Ahead:           style.Hex("#0F766E"),
	Behind:          style.Hex("#C2410C"),
	HealthOK:        style.Hex("#16A34A"),
	HealthWarn:      style.Hex("#D97706"),
	HealthErr:       style.Hex("#DC2626"),
	WorktreeBadge:   style.Hex("#6D28D9"),
	WorktreeBadgeBg: style.RGBA(109, 40, 217, 0.10),
	StagedBadge:     style.Hex("#1A7F37"),
	StagedBadgeBg:   style.RGBA(26, 127, 55, 0.11),
	HunkHeaderBg:    style.Hex("#F3F5F7"),
	HunkHeaderText:  style.Hex("#57606A"),
	Danger:          style.Hex("#CF222E"),
	DangerBg:        style.RGBA(207, 34, 46, 0.09),
	GraphLaneColors: [8]LaneColor{
		laneColor("#C27803", "#FEF3C7", "#D99B26", "#8A4F00", "#FDE68A", "#B4690E", "#5C3400"),
		laneColor("#C25E00", "#FFEDD5", "#DF8A43", "#9A4300", "#FED7AA", "#C25E00", "#662B00"),
		laneColor("#DC2626", "#FEE2E2", "#E87171", "#B91C1C", "#FECACA", "#DC2626", "#7F1D1D"),
		laneColor("#15803D", "#DCFCE7", "#4EAD6F", "#166534", "#BBF7D0", "#15803D", "#14532D"),
		laneColor("#0284C7", "#E0F2FE", "#4DA8DA", "#0369A1", "#BAE6FD", "#0284C7", "#0C4A6E"),
		laneColor("#DB2777", "#FCE7F3", "#E675A8", "#9D174D", "#FBCFE8", "#DB2777", "#701A43"),
		laneColor("#7C3AED", "#F3E8FF", "#A77DF2", "#6D28D9", "#DDD6FE", "#7C3AED", "#4C1D95"),
		laneColor("#0F766E", "#CCFBF1", "#45A89F", "#115E59", "#99F6E4", "#0F766E", "#134E4A"),
	},
	TagBadge:         style.Hex("#4338CA"),
	TagBadgeBg:       style.RGBA(99, 102, 241, 0.11),
	TagBadgeBorder:   style.RGBA(99, 102, 241, 0.36),
	FolderIcon:       style.Hex("#3B82F6"),
	FileSelectedBg:   style.Hex("#1A6FE0"),
	BannerWarnBg:     style.Hex("#FEF3C7"),
	BannerWarnBorder: style.RGBA(217, 119, 6, 0.30),
	BannerWarnText:   style.Hex("#78350F"),
	BehindBg:         style.RGBA(194, 65, 12, 0.12),

	SynKeyword:     style.Hex("#9F1D5C"),
	SynString:      style.Hex("#0A5C36"),
	SynComment:     style.Hex("#6E7781"),
	SynType:        style.Hex("#0550AE"),
	SynFunction:    style.Hex("#6639BA"),
	SynNumber:      style.Hex("#9A3412"),
	SynOperator:    style.Hex("#24292F"),
	SynPunctuation: style.Hex("#57606A"),
	SynAttribute:   style.Hex("#0E7490"),
	SynPlain:       style.Hex("#18191B"),
})

var darkPalette = withGraphStrokes(Palette{
	Dark: true,

	BgCanvas:           style.Hex("#141517"),
	BgSidebar:          style.Hex("#17181B"),
	BgPane:             style.Hex("#1A1B1E"),
	BgElevated:         style.Hex("#222428"),
	BgControl:          style.Hex("#26282D"),
	BgHover:            style.RGBA(255, 255, 255, 0.06),
	BgPressed:          style.RGBA(255, 255, 255, 0.10),
	BgSelected:         style.RGBA(46, 196, 182, 0.16),
	BgSelectedInactive: style.RGBA(255, 255, 255, 0.08),
	BgInput:            style.Hex("#101113"),
	BgToolbar:          style.Hex("#17181B"),
	ToastBg:            style.Hex("#282B31"),
	ToastText:          style.Hex("#F2F4F8"),
	Backdrop:           style.RGBA(0, 0, 0, 0.56),

	BorderHairline: style.RGBA(255, 255, 255, 0.08),
	BorderFocus:    style.RGBA(46, 196, 182, 0.60),
	BorderStrong:   style.RGBA(255, 255, 255, 0.15),

	TextPrimary:   style.Hex("#ECEEF2"),
	TextSecondary: style.Hex("#A6ACB8"),
	TextMuted:     style.Hex("#6E7480"),
	TextInverse:   style.Hex("#FFFFFF"),

	Accent:          style.Hex("#2EC4B6"),
	AccentFill:      style.Hex("#168074"),
	AccentHover:     style.Hex("#1C9688"),
	AccentPressed:   style.Hex("#116A60"),
	AccentSubtle:    style.RGBA(46, 196, 182, 0.16),
	CompareBg:       style.RGBA(46, 196, 182, 0.18),
	CompareBadgeB:   style.Hex("#C4B5FD"),
	CompareBadgeBBg: style.RGBA(167, 139, 250, 0.16),
	Selection:       style.RGBA(46, 196, 182, 0.30),
	Added:           style.Hex("#3FB950"),
	AddedBg:         style.RGBA(63, 185, 80, 0.13),
	AddedWordBg:     style.RGBA(63, 185, 80, 0.30),
	Removed:         style.Hex("#F85149"),
	RemovedBg:       style.RGBA(248, 81, 73, 0.13),
	RemovedWordBg:   style.RGBA(248, 81, 73, 0.30),
	Modified:        style.Hex("#E3A02B"),
	Untracked:       style.Hex("#8B949E"),
	Renamed:         style.Hex("#A78BFA"),
	Ahead:           style.Hex("#38BDF8"),
	Behind:          style.Hex("#FB923C"),
	HealthOK:        style.Hex("#34D399"),
	HealthWarn:      style.Hex("#FBBF24"),
	HealthErr:       style.Hex("#F87171"),
	WorktreeBadge:   style.Hex("#C4B5FD"),
	WorktreeBadgeBg: style.RGBA(167, 139, 250, 0.14),
	StagedBadge:     style.Hex("#4ADE80"),
	StagedBadgeBg:   style.RGBA(74, 222, 128, 0.14),
	HunkHeaderBg:    style.Hex("#1C2026"),
	HunkHeaderText:  style.Hex("#8B949E"),
	Danger:          style.Hex("#F85149"),
	DangerBg:        style.RGBA(248, 81, 73, 0.14),
	GraphLaneColors: [8]LaneColor{
		laneColor("#E5A033", "#332612", "#B87D22", "#F6C667", "#4D3510", "#E5A033", "#FFF3D6"),
		laneColor("#D88A4B", "#2F2116", "#A86834", "#F0B27A", "#472D16", "#D88A4B", "#FFEAD6"),
		laneColor("#E5534B", "#331818", "#B53D37", "#FF8A82", "#4D1D1B", "#E5534B", "#FFE4E2"),
		laneColor("#3FB950", "#162C1B", "#2E8A3B", "#74E082", "#1C3D23", "#3FB950", "#DCFCE7"),
		laneColor("#3B9EFF", "#152638", "#2B77C4", "#7CC4FF", "#1B3857", "#3B9EFF", "#E0F2FE"),
		laneColor("#E05D97", "#321926", "#AD4272", "#F792BE", "#4A1F36", "#E05D97", "#FCE7F3"),
		laneColor("#A371F7", "#261C38", "#7C52C4", "#C7A6FF", "#382657", "#A371F7", "#F3E8FF"),
		laneColor("#2EC4B6", "#132B29", "#219489", "#6DE3D7", "#183F3C", "#2EC4B6", "#CCFBF1"),
	},
	TagBadge:         style.Hex("#A5B4FC"),
	TagBadgeBg:       style.RGBA(129, 140, 248, 0.16),
	TagBadgeBorder:   style.RGBA(129, 140, 248, 0.45),
	FolderIcon:       style.Hex("#5BA8F5"),
	FileSelectedBg:   style.Hex("#1D6FD8"),
	BannerWarnBg:     style.Hex("#262015"),
	BannerWarnBorder: style.RGBA(251, 191, 36, 0.30),
	BannerWarnText:   style.Hex("#FDE68A"),
	BehindBg:         style.RGBA(251, 146, 60, 0.14),

	SynKeyword:     style.Hex("#F472B6"),
	SynString:      style.Hex("#86EFAC"),
	SynComment:     style.Hex("#6B7280"),
	SynType:        style.Hex("#7DD3FC"),
	SynFunction:    style.Hex("#C4B5FD"),
	SynNumber:      style.Hex("#FDBA74"),
	SynOperator:    style.Hex("#CBD5E1"),
	SynPunctuation: style.Hex("#8B949E"),
	SynAttribute:   style.Hex("#5EEAD4"),
	SynPlain:       style.Hex("#E6EDF3"),
})

// Light returns the calibrated light appearance palette.
func Light() Palette { return ForAppearance(false) }

// Dark returns the calibrated dark appearance palette.
func Dark() Palette { return ForAppearance(true) }

// ForAppearance returns Dark() when dark is true and Light() otherwise.
func ForAppearance(dark bool) Palette {
	return ForAppearanceAndScale(dark, 12, 12)
}

func ForAppearanceAndScale(dark bool, uiSize, monoSize int) Palette {
	p := lightPalette
	if dark {
		p = darkPalette
	}
	p.Metrics = MetricsForFontSize(uiSize, monoSize)
	return p
}

// UITheme builds a MyGo *ui.Theme synchronized with p for use with ui.Themed.
func (p Palette) UITheme() *ui.Theme {
	m := p.Metrics
	if m.UISize == 0 {
		m = DefaultMetrics()
	}
	return p.UIThemeFor(m)
}

func (p Palette) UIThemeFor(m Metrics) *ui.Theme {
	var t *ui.Theme
	if p.Dark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	t.Background = p.BgCanvas
	t.Surface = p.BgControl
	t.SurfaceHover = p.BgHover
	t.SurfacePressed = p.BgPressed
	t.Border = p.BorderHairline
	t.BorderStrong = p.BorderStrong
	t.Text = p.TextPrimary
	t.TextMuted = p.TextMuted
	t.Accent = p.AccentFill
	t.AccentHover = p.AccentHover
	t.AccentPressed = p.AccentPressed
	t.AccentText = p.TextInverse
	t.InactiveAccent = p.BgSelectedInactive
	t.Danger = p.Danger
	t.Warning = p.HealthWarn
	t.Success = p.HealthOK
	t.Selection = p.Selection
	t.Focus = p.BorderFocus
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	t.Inverse = p.ToastBg
	t.InverseText = p.ToastText
	t.Radius = RadiusMd
	t.FontSize = m.FontBody
	t.Spacing = 3
	t.ScrollbarStyle = ui.ScrollbarStyle{
		TrackWidth: 10,
		ThumbWidth: 6,
		MinLength:  28,
	}
	return t
}

// SyntaxColor maps Chroma token type strings (e.g. "KeywordDeclaration",
// "LiteralString", "CommentSingle") or normalized category names ("keyword",
// "string", "comment", etc.) to high-contrast colors legible over diff tints.
func (p Palette) SyntaxColor(tokenType string) style.Color {
	switch normalizeSyntaxCategory(tokenType) {
	case "keyword":
		return p.SynKeyword
	case "string":
		return p.SynString
	case "comment":
		return p.SynComment
	case "type":
		return p.SynType
	case "function":
		return p.SynFunction
	case "number":
		return p.SynNumber
	case "operator":
		return p.SynOperator
	case "punctuation":
		return p.SynPunctuation
	case "attribute":
		return p.SynAttribute
	default:
		return p.SynPlain
	}
}

// SyntaxItalic reports whether the token type should render italic (comments).
func (p Palette) SyntaxItalic(tokenType string) bool {
	return normalizeSyntaxCategory(tokenType) == "comment"
}

func normalizeSyntaxCategory(tokenType string) string {
	k := strings.ToLower(strings.TrimSpace(tokenType))
	switch {
	case k == "":
		return "plain"
	case k == "keywordconstant" || k == "number" || strings.HasPrefix(k, "literalnumber"):
		return "number"
	case k == "keywordpseudo" || k == "type" ||
		strings.HasPrefix(k, "nameclass") ||
		strings.HasPrefix(k, "namenamespace") ||
		strings.HasPrefix(k, "namebuiltin"):
		return "type"
	case k == "keyword" || strings.HasPrefix(k, "keyword"):
		return "keyword"
	case k == "string" || strings.HasPrefix(k, "literalstring"):
		return "string"
	case k == "comment" || strings.HasPrefix(k, "comment"):
		return "comment"
	case k == "function" || strings.HasPrefix(k, "namefunction") || strings.HasPrefix(k, "namedecorator"):
		return "function"
	case k == "operator" || strings.HasPrefix(k, "operator"):
		return "operator"
	case k == "punctuation" || strings.HasPrefix(k, "punctuation"):
		return "punctuation"
	case k == "attribute" ||
		strings.HasPrefix(k, "nameattribute") ||
		strings.HasPrefix(k, "nametag") ||
		strings.HasPrefix(k, "nameproperty"):
		return "attribute"
	default:
		return "plain"
	}
}
