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
	ToolbarHeight, ToolbarIconSize, ToolbarCapsuleHeight                                               float32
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
	toolbarH := max(48, 52+step)
	toolbarIcon := float32(math.Round(float64(15 + (u-12)*0.7)))
	toolbarCapsule := max(28, 32+float32(math.Round(float64((u-12)*1.5))))
	return Metrics{
		UISize: uiSize, MonoSize: monoSize,
		FontCaption: caption, FontBodySm: u, FontBody: u + 1, FontModalTitle: u + 3,
		FontMono: mono, FontMonoMeta: meta,
		ToolbarHeight: toolbarH, ToolbarIconSize: toolbarIcon, ToolbarCapsuleHeight: toolbarCapsule,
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
	MainStageMinWidth        float32 = 570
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
	ToolbarHeight            float32 = 52
	SubHeaderHeight          float32 = 32
	GroupHeaderHeight        float32 = 24
	RepoRowHeight            float32 = 28
	WorktreeRowHeight        float32 = 24
	FileRowHeight            float32 = 24
	HunkHeaderHeight         float32 = 28
	DiffLineHeight           float32 = 20

	ChangesUnstagedDefaultPct = config.ChangesUnstagedDefaultPct
	ChangesUnstagedMinPct     = config.ChangesUnstagedMinPct
	ChangesUnstagedMaxPct     = config.ChangesUnstagedMaxPct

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
	BgSettingsRail     style.Color
	BgSettingsCanvas   style.Color
	BgCard             style.Color
	BgInset            style.Color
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
	AccentText                                style.Color
	AccentHover                               style.Color
	AccentPressed                             style.Color
	AccentSubtle                              style.Color
	HostRemote                                style.Color
	HostRemoteSubtle                          style.Color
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

func laneColor(stroke, text string) LaneColor {
	line := style.Hex(stroke)
	fg := style.Hex(text)
	return LaneColor{
		Stroke: line, PillBg: line.Alpha(.13), PillBorder: line.Alpha(.26), PillText: fg,
		ActiveBg: line.Alpha(.14), ActiveBorder: line.Alpha(.43), ActiveText: fg,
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
	BgSidebar:          style.Hex("#F2F3F5"),
	BgPane:             style.Hex("#F8F9FA"),
	BgElevated:         style.Hex("#FFFFFF"),
	BgControl:          style.Hex("#E9EBEE"),
	BgHover:            style.RGBA(15, 23, 42, 0.045),
	BgPressed:          style.RGBA(15, 23, 42, 0.08),
	BgSelected:         style.RGBA(13, 148, 136, 0.1),
	BgSelectedInactive: style.RGBA(15, 23, 42, 0.06),
	BgInput:            style.Hex("#EEEFF2"),
	BgToolbar:          style.Hex("#F8F9FA"),
	BgSettingsRail:     style.Hex("#F1F3F6"),
	BgSettingsCanvas:   style.Hex("#F7F8FA"),
	BgCard:             style.Hex("#FFFFFF"),
	BgInset:            style.Hex("#EEF0F4"),
	ToastBg:            style.Hex("#1C1E22"),
	ToastText:          style.Hex("#F4F5F7"),
	Backdrop:           style.RGBA(15, 23, 42, 0.24),

	BorderHairline: style.RGBA(15, 23, 42, 0.075),
	BorderFocus:    style.RGBA(13, 148, 136, 0.5),
	BorderStrong:   style.RGBA(15, 23, 42, 0.13),

	TextPrimary:   style.Hex("#18191B"),
	TextSecondary: style.Hex("#4E525A"),
	TextMuted:     style.Hex("#7A808A"),
	TextInverse:   style.Hex("#FFFFFF"),

	Accent:          style.Hex("#0D9488"),
	AccentFill:      style.Hex("#0D9488"),
	AccentText:      style.Hex("#071715"),
	AccentHover:     style.Hex("#0B7F75"),
	AccentPressed:   style.Hex("#096960"),
	AccentSubtle:     style.RGBA(13, 148, 136, 0.1),
	HostRemote:       style.Hex("#1D4ED8"),
	HostRemoteSubtle: style.RGBA(29, 78, 216, 0.10),
	CompareBg:        style.RGBA(13, 148, 136, 0.14),
	CompareBadgeB:   style.Hex("#6D28D9"),
	CompareBadgeBBg: style.RGBA(109, 40, 217, 0.12),
	Selection:       style.RGBA(13, 148, 136, 0.22),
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
	WorktreeBadge:   style.Hex("#64748B"),
	WorktreeBadgeBg: style.RGBA(15, 23, 42, 0.06),
	StagedBadge:     style.Hex("#1A7F37"),
	StagedBadgeBg:   style.RGBA(26, 127, 55, 0.11),
	HunkHeaderBg:    style.Hex("#F3F5F7"),
	HunkHeaderText:  style.Hex("#57606A"),
	Danger:          style.Hex("#CF222E"),
	DangerBg:        style.RGBA(207, 34, 46, 0.09),
	GraphLaneColors: [8]LaneColor{
		laneColor("#428F85", "#286860"),
		laneColor("#5E83A2", "#3A6082"),
		laneColor("#A27E4E", "#77572E"),
		laneColor("#8C77A3", "#6B5484"),
		laneColor("#6D926E", "#446D4B"),
		laneColor("#A5767D", "#85555E"),
		laneColor("#73849D", "#526580"),
		laneColor("#6E909B", "#436B78"),
	},
	TagBadge:         style.Hex("#586476"),
	TagBadgeBg:       style.RGBA(15, 23, 42, 0.06),
	TagBadgeBorder:   style.RGBA(15, 23, 42, 0.14),
	FileSelectedBg:   style.RGBA(13, 148, 136, 0.12),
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

	BgCanvas:           style.Hex("#111215"),
	BgSidebar:          style.Hex("#181A1F"),
	BgPane:             style.Hex("#15171B"),
	BgElevated:         style.Hex("#1D1F25"),
	BgControl:          style.Hex("#20232A"),
	BgHover:            style.RGBA(255, 255, 255, 0.045),
	BgPressed:          style.RGBA(255, 255, 255, 0.08),
	BgSelected:         style.RGBA(20, 184, 166, 0.14),
	BgSelectedInactive: style.RGBA(255, 255, 255, 0.06),
	BgInput:            style.Hex("#0D0E11"),
	BgToolbar:          style.Hex("#15171B"),
	BgSettingsRail:     style.Hex("#14161B"),
	BgSettingsCanvas:   style.Hex("#191B21"),
	BgCard:             style.Hex("#1F222A"),
	BgInset:            style.Hex("#13151A"),
	ToastBg:            style.Hex("#282B31"),
	ToastText:          style.Hex("#F2F4F8"),
	Backdrop:           style.RGBA(4, 6, 10, 0.62),

	BorderHairline: style.RGBA(255, 255, 255, 0.065),
	BorderFocus:    style.RGBA(20, 184, 166, 0.55),
	BorderStrong:   style.RGBA(255, 255, 255, 0.12),

	TextPrimary:   style.Hex("#EDEEF0"),
	TextSecondary: style.Hex("#9FA5B0"),
	TextMuted:     style.Hex("#6B7280"),
	TextInverse:   style.Hex("#FFFFFF"),

	Accent:          style.Hex("#14B8A6"),
	AccentFill:      style.Hex("#0F9688"),
	AccentText:      style.Hex("#071715"),
	AccentHover:     style.Hex("#14A899"),
	AccentPressed:   style.Hex("#0D7D72"),
	AccentSubtle:     style.RGBA(20, 184, 166, 0.14),
	HostRemote:       style.Hex("#60A5FA"),
	HostRemoteSubtle: style.RGBA(96, 165, 250, 0.13),
	CompareBg:        style.RGBA(20, 184, 166, 0.18),
	CompareBadgeB:   style.Hex("#C4B5FD"),
	CompareBadgeBBg: style.RGBA(167, 139, 250, 0.16),
	Selection:       style.RGBA(20, 184, 166, 0.26),
	Added:           style.Hex("#34D399"),
	AddedBg:         style.RGBA(52, 211, 153, 0.13),
	AddedWordBg:     style.RGBA(52, 211, 153, 0.3),
	Removed:         style.Hex("#F87171"),
	RemovedBg:       style.RGBA(248, 113, 113, 0.13),
	RemovedWordBg:   style.RGBA(248, 113, 113, 0.3),
	Modified:        style.Hex("#E5A93B"),
	Untracked:       style.Hex("#8B949E"),
	Renamed:         style.Hex("#A78BFA"),
	Ahead:           style.Hex("#67B8E8"),
	Behind:          style.Hex("#E8965A"),
	HealthOK:        style.Hex("#34D399"),
	HealthWarn:      style.Hex("#E5A93B"),
	HealthErr:       style.Hex("#F87171"),
	WorktreeBadge:   style.Hex("#8E95A3"),
	WorktreeBadgeBg: style.RGBA(255, 255, 255, 0.06),
	StagedBadge:     style.Hex("#34D399"),
	StagedBadgeBg:   style.RGBA(52, 211, 153, 0.12),
	HunkHeaderBg:    style.Hex("#1C2026"),
	HunkHeaderText:  style.Hex("#8B949E"),
	Danger:          style.Hex("#F87171"),
	DangerBg:        style.RGBA(248, 113, 113, 0.12),
	GraphLaneColors: [8]LaneColor{
		laneColor("#279E95", "#82C9C0"),
		laneColor("#729AB9", "#A8C5DE"),
		laneColor("#B49468", "#D4B68A"),
		laneColor("#A190B5", "#C7B6D9"),
		laneColor("#789C80", "#A7C5AC"),
		laneColor("#AE8083", "#D3A6A9"),
		laneColor("#8294AD", "#AEBDD1"),
		laneColor("#799EAA", "#A6C5CE"),
	},
	TagBadge:         style.Hex("#9CA3AF"),
	TagBadgeBg:       style.RGBA(255, 255, 255, 0.06),
	TagBadgeBorder:   style.RGBA(255, 255, 255, 0.14),
	FileSelectedBg:   style.RGBA(20, 184, 166, 0.16),
	BannerWarnBg:     style.Hex("#262015"),
	BannerWarnBorder: style.RGBA(251, 191, 36, 0.30),
	BannerWarnText:   style.Hex("#FDE68A"),
	BehindBg:         style.RGBA(232, 150, 90, 0.12),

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
	t.AccentText = p.AccentText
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

type syntaxCategory uint8

const (
	synPlain syntaxCategory = iota
	synKeyword
	synString
	synComment
	synType
	synFunction
	synNumber
	synOperator
	synPunctuation
	synAttribute
)

// SyntaxStyle maps Chroma token type strings (e.g. "KeywordDeclaration",
// "LiteralString", "CommentSingle") or normalized category names ("keyword",
// "string", "comment", etc.) to high-contrast colors and italic flags without
// allocating.
func (p Palette) SyntaxStyle(tokenType string) (style.Color, bool) {
	switch classifySyntaxCategory(tokenType) {
	case synKeyword:
		return p.SynKeyword, false
	case synString:
		return p.SynString, false
	case synComment:
		return p.SynComment, true
	case synType:
		return p.SynType, false
	case synFunction:
		return p.SynFunction, false
	case synNumber:
		return p.SynNumber, false
	case synOperator:
		return p.SynOperator, false
	case synPunctuation:
		return p.SynPunctuation, false
	case synAttribute:
		return p.SynAttribute, false
	default:
		return p.SynPlain, false
	}
}

// SyntaxColor maps Chroma token type strings (e.g. "KeywordDeclaration",
// "LiteralString", "CommentSingle") or normalized category names ("keyword",
// "string", "comment", etc.) to high-contrast colors legible over diff tints.
func (p Palette) SyntaxColor(tokenType string) style.Color {
	c, _ := p.SyntaxStyle(tokenType)
	return c
}

// SyntaxItalic reports whether the token type should render italic (comments).
func (p Palette) SyntaxItalic(tokenType string) bool {
	return classifySyntaxCategory(tokenType) == synComment
}

func asciiEqualFold(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func asciiHasPrefixFold(s, lowerPrefix string) bool {
	return len(s) >= len(lowerPrefix) && asciiEqualFold(s[:len(lowerPrefix)], lowerPrefix)
}

func classifySyntaxCategory(tokenType string) syntaxCategory {
	s := strings.TrimSpace(tokenType)
	if s == "" {
		return synPlain
	}
	switch s[0] | 0x20 {
	case 'k':
		if asciiHasPrefixFold(s, "keyword") {
			rest := s[len("keyword"):]
			if asciiEqualFold(rest, "constant") {
				return synNumber
			}
			if asciiEqualFold(rest, "pseudo") {
				return synType
			}
			return synKeyword
		}
	case 'l':
		if asciiHasPrefixFold(s, "literal") {
			rest := s[len("literal"):]
			if asciiHasPrefixFold(rest, "string") {
				return synString
			}
			if asciiHasPrefixFold(rest, "number") {
				return synNumber
			}
		}
	case 'c':
		if asciiHasPrefixFold(s, "comment") {
			return synComment
		}
	case 'n':
		if asciiEqualFold(s, "number") {
			return synNumber
		}
		if asciiHasPrefixFold(s, "name") {
			rest := s[len("name"):]
			switch {
			case asciiHasPrefixFold(rest, "class"),
				asciiHasPrefixFold(rest, "namespace"),
				asciiHasPrefixFold(rest, "builtin"):
				return synType
			case asciiHasPrefixFold(rest, "function"),
				asciiHasPrefixFold(rest, "decorator"):
				return synFunction
			case asciiHasPrefixFold(rest, "attribute"),
				asciiHasPrefixFold(rest, "tag"),
				asciiHasPrefixFold(rest, "property"):
				return synAttribute
			}
		}
	case 's':
		if asciiEqualFold(s, "string") {
			return synString
		}
	case 't':
		if asciiEqualFold(s, "type") {
			return synType
		}
	case 'f':
		if asciiEqualFold(s, "function") {
			return synFunction
		}
	case 'o':
		if asciiHasPrefixFold(s, "operator") {
			return synOperator
		}
	case 'p':
		if asciiHasPrefixFold(s, "punctuation") {
			return synPunctuation
		}
	case 'a':
		if asciiEqualFold(s, "attribute") {
			return synAttribute
		}
	}
	return synPlain
}
