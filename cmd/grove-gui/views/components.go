package views

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ButtonVariant selects the visual hierarchy of an ActionButton.
type ButtonVariant uint8

const (
	BtnGhost ButtonVariant = iota
	BtnSecondary
	BtnPrimary
	BtnDanger
)

// StatusDot renders a 6px circular health status indicator.
func StatusDot(p theme.Palette, status model.HealthStatus) ui.Element {
	col := p.TextMuted
	label := "Unknown"
	switch status {
	case model.HealthOK:
		col = p.HealthOK
		label = "Healthy"
	case model.HealthWarn:
		col = p.HealthWarn
		label = "Warning"
	case model.HealthError:
		col = p.HealthErr
		label = "Error"
	}
	return ui.Box().
		Label(label).
		Style(
			s.Width(6),
			s.Height(6),
			s.Radius(3),
			s.Background(col),
			s.NoShrink(true),
		)
}

// Badge renders a compact tabular-numeral monospace pill.
func Badge(p theme.Palette, label string, fg, bg s.Color, textStyle ...s.Attr) ui.Element {
	return ui.Row().
		Style(
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Padding(1, 5),
			s.Radius(theme.RadiusSm),
			s.Background(bg),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Text(label).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontWeight(s.Medium),
				s.FontFeatures("tnum"),
				s.TextColor(fg),
				s.SingleLine(true),
			).Style(textStyle...)
		})
}

// GitStatusBadge renders a fixed-width monospace git status letter (A/M/D/R/?).
func GitStatusBadge(p theme.Palette, code string) ui.Element {
	return gitStatusBadge(p, code, false)
}

func gitStatusBadge(p theme.Palette, code string, selected bool) ui.Element {
	c := strings.ToUpper(strings.TrimSpace(code))
	if c == "" {
		c = "?"
	}
	if len(c) > 1 {
		c = c[:1]
	}

	fg := p.Untracked
	bg := p.BgControl
	switch c {
	case "A":
		fg, bg = p.Added, p.AddedBg
	case "M":
		fg, bg = p.Modified, p.Modified.Alpha(0.14)
	case "D":
		fg, bg = p.Removed, p.RemovedBg
	case "U":
		fg, bg = p.Removed, p.RemovedBg
	case "R", "C":
		fg, bg = p.Renamed, p.Renamed.Alpha(0.14)
	case "?":
		fg, bg = p.Untracked, p.BgControl
	}
	if selected {
		fg, bg = p.TextInverse, p.TextInverse.Alpha(.22)
	}

	return ui.Row().
		Style(
			s.Width(max(16, p.FontCaption+5)),
			s.Height(max(16, p.FontCaption+5)),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.Background(bg),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Text(c).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontWeight(s.Bold),
				s.TextColor(fg),
				s.SingleLine(true),
			)
		})
}

// FilterChip renders a compact toggleable filter pill. Pass count < 0 to omit the counter.
func FilterChip(p theme.Palette, label string, active bool, count int, onClick func()) ui.Element {
	bg := s.Transparent
	fg := p.TextSecondary
	weight := s.Medium
	border := s.Transparent
	hoverBg := p.BgHover
	if active {
		bg = p.BgElevated
		fg = p.TextPrimary
		weight = s.Semibold
		border = p.BorderStrong
		hoverBg = p.BgElevated
	}

	btn := ui.ButtonBase().
		AccessSelected(active).
		Style(
			s.Height(max(22, p.SearchHeight-2)),
			s.Padding(0, 7),
			s.Gap(4),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusMd),
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(p.BgPressed)),
		)
	if onClick != nil {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(weight),
			s.TextColor(fg),
			s.SingleLine(true),
		)
		if count >= 0 {
			ui.Text(strconv.Itoa(count)).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		}
	})
}

// SectionHeader renders a collapsible 24px uppercase group/section header with
// an optional count (pass count < 0 to hide) and right-aligned action slots.
func SectionHeader(p theme.Palette, title string, count int, expanded bool, onToggle func(), rightSlot ...func()) ui.Element {
	chevron := "▸"
	if expanded {
		chevron = "▾"
	}

	return ui.Row().
		Style(
			s.Width(s.Fill),
			s.Height(p.FileRowHeight),
			s.Padding(0, 8),
			s.Gap(4),
			s.Align(s.Center),
		).
		Children(func() {
			toggle := ui.ButtonBase().
				Expanded(expanded).
				Style(
					s.Gap(4),
					s.Align(s.Center),
					s.Padding(2, 4),
					s.Radius(theme.RadiusSm),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(p.BgHover)),
				)
			if onToggle != nil {
				toggle = toggle.OnClick(onToggle)
			}
			toggle.Children(func() {
				ui.Text(chevron).Style(
					s.FontSize(p.FontCaption),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				)
				ui.Text(strings.ToUpper(title)).Style(
					s.FontSize(p.FontCaption),
					s.FontWeight(s.Semibold),
					s.LetterSpacing(0.6),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				)
				if count >= 0 {
					ui.Text(fmt.Sprintf("(%d)", count)).Style(
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
					)
				}
			})

			ui.Spacer()
			for _, slot := range rightSlot {
				if slot != nil {
					slot()
				}
			}
		})
}

// HairlineH renders a crisp 1px horizontal divider spanning its container width.
func HairlineH(p theme.Palette) ui.Element {
	return ui.Box().Style(
		s.Width(s.Fill),
		s.Height(1),
		s.Background(p.BorderHairline),
		s.NoShrink(true),
	)
}

// HairlineV renders a crisp 1px vertical divider spanning its container height.
func HairlineV(p theme.Palette) ui.Element {
	return ui.Box().Style(
		s.Width(1),
		s.Height(s.Fill),
		s.Background(p.BorderHairline),
		s.NoShrink(true),
	)
}

// EmptyState renders a calm centered empty-view message.
func EmptyState(p theme.Palette, title, subtitle string) ui.Element {
	return ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Padding(20),
			s.Gap(6),
		).
		Children(func() {
			ui.Text(title).Style(
				s.FontSize(p.FontBody),
				s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary),
				s.TextAlign(s.Center),
			)
			if subtitle != "" {
				ui.Text(subtitle).Style(
					s.FontSize(p.FontBodySm),
					s.TextColor(p.TextMuted),
					s.TextAlign(s.Center),
				)
			}
		})
}

// ActionButton renders a restrained native-feeling toolbar or form action button.
func ActionButton(p theme.Palette, label string, variant ButtonVariant, disabled bool, onClick func()) ui.Element {
	bg, hoverBg, pressedBg := s.Transparent, p.BgHover, p.BgPressed
	fg := p.TextPrimary
	border := s.Transparent
	weight := s.Medium

	switch variant {
	case BtnSecondary:
		bg = p.BgControl
		border = p.BorderStrong
	case BtnPrimary:
		bg = p.AccentFill
		hoverBg = p.AccentHover
		pressedBg = p.AccentPressed
		fg = p.TextInverse
		weight = s.Semibold
	case BtnDanger:
		bg = p.DangerBg
		hoverBg = p.Danger.Alpha(0.18)
		pressedBg = p.Danger.Alpha(0.26)
		fg = p.Danger
		border = p.Danger.Alpha(0.30)
	}

	cursor := s.CursorPointer
	if disabled {
		cursor = s.CursorDefault
	}

	btn := ui.ButtonBase().
		Disabled(disabled).
		Style(
			s.Height(p.SearchHeight),
			s.Padding(0, 8),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusMd),
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Cursor(cursor),
			s.NoShrink(true),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(pressedBg)),
		)
	if onClick != nil && !disabled {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontBodySm),
			s.FontWeight(weight),
			s.TextColor(fg),
			s.MinWidth(0),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
	})
}

// HunkActionPill renders a compact inline action pill for diff hunk headers.
func HunkActionPill(p theme.Palette, label string, danger bool, onClick func()) ui.Element {
	fg := p.TextSecondary
	hoverBg := p.AccentSubtle
	hoverFg := p.Accent
	if danger {
		hoverBg = p.DangerBg
		hoverFg = p.Danger
	}

	btn := ui.ButtonBase().
		Style(
			s.Height(max(20, p.SearchHeight-4)),
			s.Padding(0, 6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.Background(p.BgControl),
			s.BorderWidth(1),
			s.BorderColor(p.BorderHairline),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.TextColor(fg),
			s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
			s.Pressed(s.Background(p.BgPressed)),
		)
	if onClick != nil {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.SingleLine(true),
		)
	})
}

// DiffLineView renders a single fixed-height (20px) diff row with optional
// old/new line number gutters, status bar/sign, and Chroma-highlighted tokens.
func DiffLineView(p theme.Palette, line model.DiffLine, showGutter bool) ui.Element {
	rowBg := p.BgCanvas
	barCol := s.Transparent
	sign := " "
	signCol := p.TextMuted

	switch line.Kind {
	case model.DiffAddition:
		rowBg = p.AddedBg
		barCol = p.Added
		sign = "+"
		signCol = p.Added
	case model.DiffDeletion:
		rowBg = p.RemovedBg
		barCol = p.Removed
		sign = "-"
		signCol = p.Removed
	case model.DiffMeta:
		rowBg = p.HunkHeaderBg
		signCol = p.HunkHeaderText
	}

	return ui.Row().
		Style(
			s.Width(s.Fill),
			s.Height(p.DiffLineHeight),
			s.Align(s.Center),
			s.Background(rowBg),
		).
		Children(func() {
			if showGutter {
				gutterNum(p, line.OldLine)
				gutterNum(p, line.NewLine)
				HairlineV(p)
			}

			ui.Box().Style(
				s.Width(2),
				s.Height(s.Fill),
				s.Background(barCol),
				s.NoShrink(true),
			)

			ui.Text(sign).Style(
				s.Width(16),
				s.TextAlign(s.Center),
				s.Font(theme.FontMono),
				s.FontSize(p.FontMono),
				s.FixedLineHeight(p.DiffLineHeight),
				s.TextColor(signCol),
				s.NoShrink(true),
				s.SingleLine(true),
			)

			codeStyle := s.Of(
				s.Font(theme.FontMono),
				s.FontSize(p.FontMono),
				s.FixedLineHeight(p.DiffLineHeight),
				s.NoWrap(true),
				s.TabSize(4),
				s.Grow(1),
			)

			if len(line.Tokens) > 0 {
				ui.Spans(diffSpans(p, line.Tokens)).Style(codeStyle)
			} else {
				textCol := p.SynPlain
				if line.Kind == model.DiffMeta {
					textCol = p.HunkHeaderText
				}
				ui.Text(line.Text).Style(codeStyle, s.TextColor(textCol))
			}
		})
}

func gutterNum(p theme.Palette, n int) {
	txt := ""
	if n > 0 {
		txt = strconv.Itoa(n)
	}
	ui.Text(txt).Style(
		s.Width(p.GutterColWidth),
		s.Padding(0, 4),
		s.TextAlign(s.End),
		s.Font(theme.FontMono),
		s.FontSize(p.FontMonoMeta),
		s.FontFeatures("tnum"),
		s.FixedLineHeight(p.DiffLineHeight),
		s.TextColor(p.TextMuted),
		s.NoShrink(true),
		s.SingleLine(true),
	)
}

func diffSpans(p theme.Palette, tokens []model.HighlightToken) []ui.Span {
	spans := make([]ui.Span, len(tokens))
	for i, tok := range tokens {
		col := p.SyntaxColor(tok.Type)
		if tok.Type == "" && tok.ColorHex != "" {
			if parsed, err := s.ParseHex(tok.ColorHex); err == nil {
				col = parsed
			}
		}
		attrs := s.TextColor(col)
		if p.SyntaxItalic(tok.Type) {
			attrs = s.Of(attrs, s.Italic(true))
		}
		spans[i] = ui.Span{Text: tok.Text, Style: attrs}
	}
	return spans
}

var (
	modalShadow = []s.BoxShadow{
		{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.14)},
		{Y: 18, Blur: 48, Color: s.RGBA(0, 0, 0, 0.28)},
	}
	cardShadow = []s.BoxShadow{
		{Y: 2, Blur: 10, Color: s.RGBA(0, 0, 0, 0.08)},
	}
	toastShadow = []s.BoxShadow{
		{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.24)},
	}
)

func safeCall(fn func()) {
	if fn != nil {
		fn()
	}
}

// FormatBytes formats a byte count into a compact human-readable string (e.g. "1.8 GB").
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
	val := float64(b) / float64(div)
	if val >= 100 {
		return fmt.Sprintf("%.0f %s", val, suffixes[exp])
	}
	return fmt.Sprintf("%.1f %s", val, suffixes[exp])
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return t.Format("Jan 02")
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("Jan 02")
	}
}

// SegmentedControl renders a recessed concentric segmented switcher.
func SegmentedControl(p theme.Palette, labels []string, active int, fill bool, onSelect func(int)) ui.Element {
	rowStyle := []s.Attr{
		s.Padding(2),
		s.Gap(2),
		s.Align(s.Center),
		s.Radius(theme.RadiusMd + 2),
		s.Background(p.BgInput),
		s.BorderWidth(1),
		s.BorderColor(p.BorderHairline),
	}
	if fill {
		rowStyle = append(rowStyle, s.Width(s.Fill))
	} else {
		rowStyle = append(rowStyle, s.NoShrink(true))
	}
	return ui.Row().Style(rowStyle...).Children(func() {
		for i, label := range labels {
			idx := i
			selected := idx == active
			bg := s.Transparent
			fg := p.TextSecondary
			weight := s.Medium
			border := s.Transparent
			if selected {
				bg = p.BgElevated
				fg = p.TextPrimary
				weight = s.Semibold
				border = p.BorderStrong
			}
			itemStyle := []s.Attr{
				s.Height(max(20, p.SearchHeight-4)),
				s.Padding(0, 8),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Radius(theme.RadiusMd),
				s.Background(bg),
				s.BorderWidth(1),
				s.BorderColor(border),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.BgHover)),
			}
			if selected {
				itemStyle = append(itemStyle, s.Hover(s.Background(p.BgElevated)))
			}
			if fill {
				itemStyle = append(itemStyle, s.Grow(1), s.Basis(0), s.MinWidth(0))
			} else {
				itemStyle = append(itemStyle, s.NoShrink(true))
			}
			btn := ui.ButtonBase().AccessSelected(selected).Style(itemStyle...)
			if onSelect != nil {
				btn = btn.OnClick(func() { onSelect(idx) })
			}
			btn.Children(func() {
				ui.Text(label).Style(
					s.FontSize(p.FontCaption),
					s.FontWeight(weight),
					s.TextColor(fg),
					s.SingleLine(true),
				)
			})
		}
	})
}

// MiniAction renders a compact 18px inline ghost button for row/header actions.
func MiniAction(p theme.Palette, label, tooltip string, danger bool, onClick func()) ui.Element {
	return miniAction(p, label, tooltip, danger, false, onClick)
}

func miniAction(p theme.Palette, label, tooltip string, danger, selected bool, onClick func()) ui.Element {
	fg, hoverBg, pressedBg := p.TextSecondary, p.BgHover, p.BgPressed
	if danger {
		fg = p.Removed
		hoverBg = p.DangerBg
	}
	if selected {
		fg, hoverBg, pressedBg = p.TextInverse, p.TextInverse.Alpha(.22), p.TextInverse.Alpha(.32)
	}
	btn := ui.ButtonBase().
		Style(
			s.Height(max(18, p.SearchHeight-6)),
			s.MinWidth(18),
			s.Padding(0, 4),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(pressedBg)),
		)
	if tooltip != "" {
		btn = btn.Tooltip(tooltip).Label(tooltip)
	}
	if onClick != nil {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Semibold),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func splitDirBase(rel string) (dir, base string) {
	idx := strings.LastIndex(rel, "/")
	if idx < 0 {
		return "", rel
	}
	return rel[:idx+1], rel[idx+1:]
}
