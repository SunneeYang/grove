package views

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type inputSnapshot struct {
	text string
	edit uint64
}

var inputEditSequence atomic.Uint64

// NextInputEdit orders local input edits and controller-side resets.
func NextInputEdit() uint64 { return inputEditSequence.Add(1) }

func bindInputSignal(read func() inputSnapshot, send func(string, ...uint64)) (*ui.Signal[string], func()) {
	initial := ui.Untrack(read)
	sig, lastEdit := ui.NewSignal(initial.text), initial.edit
	ui.Watch(read, func(value, _ inputSnapshot) {
		// Controller snapshots may arrive after a newer keystroke or IME edit.
		if value.edit >= lastEdit && value.text != sig.Peek() {
			sig.Set(value.text)
		}
	})
	return sig, func() {
		if send != nil {
			lastEdit = NextInputEdit()
			send(sig.Get(), lastEdit)
		}
	}
}

// ButtonVariant selects the visual hierarchy of an ActionButton.
type ButtonVariant uint8

const (
	BtnGhost ButtonVariant = iota
	BtnSecondary
	BtnPrimary
	BtnDanger
	BtnDangerPrimary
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
			ui.Text(label).TooltipTruncated().Style(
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

// ConflictCodeBadge renders a 2-letter Git porcelain conflict badge (UU, AA, DU, UD, DD, AU, UA)
// or BIN for binary conflicts, using amber for content conflicts and red for delete-involved codes.
func ConflictCodeBadge(p theme.Palette, code string, isBinary bool) ui.Element {
	c := strings.ToUpper(strings.TrimSpace(code))
	if isBinary {
		c = "BIN"
	} else if c == "" {
		c = "U"
	} else if len(c) > 3 {
		c = c[:2]
	}
	fg, bg := p.Modified, p.Modified.Alpha(0.14)
	switch c {
	case "DU", "UD", "DD":
		fg, bg = p.Removed, p.RemovedBg
	}
	minW := max(22, p.FontCaption+11)
	if len(c) >= 3 {
		minW = max(26, p.FontCaption+15)
	}
	return ui.Row().
		Style(
			s.MinWidth(minW),
			s.Height(max(16, p.FontCaption+5)),
			s.Padding(0, 3),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.Background(bg),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Text(c).Style(
				s.Font(theme.FontMono),
				s.FontSize(min(p.FontCaption, 10.5)),
				s.FontWeight(s.Semibold),
				s.FontFeatures("tnum"),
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
	hoverBg := p.BgHover
	if active {
		bg = p.BgHover
		fg = p.TextPrimary
		weight = s.Semibold
	}

	btn := ui.ButtonBase().
		AccessSelected(active).
		Style(
			s.Height(24),
			s.Padding(0, 4),
			s.Gap(3),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusMd),
			s.Background(bg),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(p.BgPressed)),
			controlTransition(),
		)
	if onClick != nil {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(min(p.FontCaption, 11)),
			s.FontWeight(weight),
			s.TextColor(fg),
			s.SingleLine(true),
		)
		if count >= 0 {
			ui.Text(strconv.Itoa(count)).Style(
				s.Font(theme.FontMono),
				s.FontSize(min(p.FontCaption, 11)),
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
				vecChevron(expanded, p.TextMuted)
				ui.Text(strings.ToUpper(title)).Style(
					s.FontSize(p.FontCaption),
					s.FontWeight(s.Semibold),
					s.LetterSpacing(0.6),
					s.TextColor(p.TextMuted),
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
func EmptyState(p theme.Palette, title, subtitle string, decoration ...func()) ui.Element {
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
			for _, draw := range decoration {
				draw()
			}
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
	return actionButton(func() theme.Palette { return p }, label, func() ButtonVariant { return variant }, func() bool { return disabled }, onClick)
}

func actionButton(palette func() theme.Palette, label string, variant func() ButtonVariant, disabled func() bool, onClick func()) ui.Element {
	return styledActionButton(palette, variant, disabled, onClick).Label(label).Children(func() {
		ui.Text(label).Style(s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
	})
}

func styledActionButton(palette func() theme.Palette, variant func() ButtonVariant, disabled func() bool, onClick func()) ui.Element {
	btn := ui.ButtonBase().Disabled(disabled).Style(
		s.Padding(0, 10), s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusMd),
		s.BorderWidth(1), s.NoShrink(true), controlTransition(),
		s.Dynamic(func() s.Attr {
			p := palette()
			bg, hoverBg, pressedBg, border := s.Transparent, p.BgHover, p.BgPressed, s.Transparent
			fg, hoverFg, pressedFg, weight := p.TextPrimary, p.TextPrimary, p.TextPrimary, s.Medium
			var shadow []s.BoxShadow
			switch variant() {
			case BtnSecondary:
				if p.Dark {
					bg, hoverBg, pressedBg = s.Hex("#252932"), s.Hex("#2C313C"), s.Hex("#21242D")
					border = s.RGBA(255, 255, 255, 0.11)
				} else {
					bg, hoverBg, pressedBg = s.Hex("#FFFFFF"), s.Hex("#F5F7FA"), s.Hex("#ECEFF3")
					border = s.RGBA(15, 23, 42, 0.13)
				}
				shadow = controlShadowFor(p)
			case BtnPrimary:
				bg, hoverBg, pressedBg = p.AccentFill, p.AccentHover, p.AccentPressed
				fg, hoverFg, pressedFg, weight = p.AccentText, p.TextInverse, p.TextInverse, s.Semibold
				if p.Dark {
					hoverFg = p.AccentText
				} else {
					fg = p.TextInverse
				}
				shadow = primaryControlShadow
			case BtnDanger:
				bg, hoverBg, pressedBg, border = p.DangerBg, p.Danger.Alpha(.18), p.Danger.Alpha(.26), p.Danger.Alpha(.30)
				fg, hoverFg, pressedFg = p.Danger, p.Danger, p.Danger
			case BtnDangerPrimary:
				if p.Dark {
					bg, hoverBg, pressedBg = s.Hex("#DC3545"), s.Hex("#E54856"), s.Hex("#BD2B38")
					border = s.RGBA(255, 255, 255, 0.10)
				} else {
					bg, hoverBg, pressedBg = s.Hex("#CF222E"), s.Hex("#B91C26"), s.Hex("#9F1720")
					border = s.RGBA(15, 23, 42, 0.08)
				}
				fg, hoverFg, pressedFg, weight = p.TextInverse, p.TextInverse, p.TextInverse, s.Semibold
				shadow = primaryControlShadow
			}
			cursor := s.CursorPointer
			if disabled() {
				cursor = s.CursorDefault
				shadow = nil
			}
			return s.Of(s.Height(p.SearchHeight), s.Background(bg), s.BorderColor(border), s.Shadow(shadow), s.Cursor(cursor),
				s.TextColor(fg), s.FontSize(p.FontBodySm), s.FontWeight(weight),
				s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)), s.Pressed(s.Background(pressedBg), s.TextColor(pressedFg)))
		}))
	ui.Effect(func() {
		p := palette()
		switch variant() {
		case BtnDanger, BtnDangerPrimary:
			if p.Dark {
				btn.FocusRingColor(p.Danger.Alpha(0.55))
			} else {
				btn.FocusRingColor(p.Danger.Alpha(0.45))
			}
		default:
			btn.FocusRingColor(s.Color{})
		}
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn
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
			controlTransition(),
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
	return diffLineView(p, line, showGutter, diffLineOpts{})
}

type diffLineOpts struct {
	wordWrap       bool
	showInvisibles bool
	scrollX        func() float32
	codeMinW       func() float32
	onCodeWidth    func(ui.Element, float32, string)
	onInvisible    func(ui.Element, invisibleLine)
}

func diffLineView(p theme.Palette, line model.DiffLine, showGutter bool, opts diffLineOpts) ui.Element {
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

	rowHeight, rowAlign := s.Height(p.DiffLineHeight), s.Align(s.Center)
	if opts.wordWrap {
		rowHeight, rowAlign = s.MinHeight(p.DiffLineHeight), s.Align(s.Stretch)
	}

	return ui.Row().
		Style(
			s.Width(s.Fill),
			rowHeight,
			rowAlign,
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

			ui.Text(sign).Unselectable().Style(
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
				s.TabSize(4),
				s.Grow(1),
				s.MinWidth(0),
			)
			if !opts.wordWrap {
				codeStyle = s.Of(codeStyle, s.NoWrap(true))
			}

			renderDiffCode(p, line, codeStyle, opts)
		})
}

func renderDiffCode(p theme.Palette, line model.DiffLine, codeStyle s.Attr, opts diffLineOpts) ui.Element {
	var el ui.Element
	if opts.showInvisibles && line.Kind != model.DiffMeta {
		spans, inv := buildInvisibleSpans(p, line)
		el = ui.Spans(spans).Style(codeStyle)
		if opts.onInvisible != nil {
			opts.onInvisible(el, inv)
		}
	} else if len(line.Tokens) > 0 {
		el = ui.Spans(diffSpans(p, line.Kind, line.Tokens)).Style(codeStyle)
	} else {
		textCol := p.SynPlain
		if line.Kind == model.DiffMeta {
			textCol = p.HunkHeaderText
		}
		el = ui.Text(line.Text).Style(codeStyle, s.TextColor(textCol))
	}
	if opts.onCodeWidth != nil && line.Kind != model.DiffMeta && (len(line.Text) > 0 || len(line.Tokens) > 0 || opts.showInvisibles) {
		w, _ := el.MeasureWithin(1e30, 1e30)
		opts.onCodeWidth(el, w, line.Text)
	}
	return el
}

func gutterNum(p theme.Palette, n int) {
	txt := ""
	if n > 0 {
		txt = strconv.Itoa(n)
	}
	ui.Text(txt).Unselectable().Style(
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

func diffSpans(p theme.Palette, lineKind model.DiffLineKind, tokens []model.HighlightToken) []ui.Span {
	spans := make([]ui.Span, len(tokens))
	for i, tok := range tokens {
		col, italic := p.SyntaxStyle(tok.Type)
		if tok.Type == "" && tok.ColorHex != "" {
			if parsed, err := s.ParseHex(tok.ColorHex); err == nil {
				col = parsed
			}
		}
		attrs := s.TextColor(col)
		if italic {
			attrs = s.Of(attrs, s.Italic(true))
		}
		if tok.Changed {
			switch lineKind {
			case model.DiffAddition:
				attrs = s.Of(attrs, s.Background(p.AddedWordBg), s.Radius(2))
			case model.DiffDeletion:
				attrs = s.Of(attrs, s.Background(p.RemovedWordBg), s.Radius(2))
			}
		}
		spans[i] = ui.Span{Text: tok.Text, Style: attrs}
	}
	return spans
}

var (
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
	return formatBytes(b, false)
}

func formatBytes(b int64, decimal bool) string {
	if b < 0 {
		return "-" + formatBytes(-b, decimal)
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
	if val >= 100 && !decimal {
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
	return segmentedControl(func() theme.Palette { return p }, labels, func() int { return active }, fill, onSelect)
}

func segmentedControl(palette func() theme.Palette, labels []string, active func() int, fill bool, onSelect func(int), available ...func(int) bool) ui.Element {
	row := ui.Row().Style(s.Padding(2), s.Gap(2), s.Align(s.Center), s.Radius(theme.RadiusMd+2), s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			p := palette()
			return s.Of(s.Background(p.BgInput), s.BorderColor(p.BorderHairline), s.Shadow(insetShadowFor(p)))
		}))
	if fill {
		row.Style(s.Width(s.Fill))
	} else {
		row.Style(s.NoShrink(true))
	}
	return row.Children(func() {
		for i, label := range labels {
			selected := func() bool { return active() == i }
			btn := ui.ButtonBase().AccessSelected(selected).Style(
				s.Padding(0, 9), s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusMd), s.BorderWidth(1),
				s.Cursor(s.CursorPointer), controlTransition(), s.Dynamic(func() s.Attr {
					p := palette()
					bg, border, hover := s.Transparent, s.Transparent, p.BgHover
					var shadow []s.BoxShadow
					if selected() {
						if p.Dark {
							bg, hover = s.Hex("#2A2F3A"), s.Hex("#2A2F3A")
							border = s.RGBA(255, 255, 255, 0.10)
						} else {
							bg, hover = s.Hex("#FFFFFF"), s.Hex("#FFFFFF")
							border = s.RGBA(15, 23, 42, 0.08)
						}
						shadow = controlShadowFor(p)
					}
					return s.Of(s.Height(max(20, p.SearchHeight-4)), s.Background(bg), s.BorderColor(border), s.Shadow(shadow), s.Hover(s.Background(hover)))
				}))
			if fill {
				btn.Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
			} else {
				btn.Style(s.NoShrink(true))
			}
			if len(available) > 0 {
				btn.Disabled(func() bool { return !available[0](i) })
			}
			if onSelect != nil {
				btn.OnClick(func() { onSelect(i) })
			}
			btn.Children(func() {
				ui.Text(label).Style(s.SingleLine(true), s.Dynamic(func() s.Attr {
					p := palette()
					fg, weight := p.TextSecondary, s.Medium
					if selected() {
						fg, weight = p.TextPrimary, s.Semibold
					}
					return s.Of(s.FontSize(p.FontCaption), s.TextColor(fg), s.FontWeight(weight))
				}))
			})
		}
	})
}

// MiniAction renders a compact 18px inline ghost button for row/header actions.
func MiniAction(p theme.Palette, label, tooltip string, danger bool, onClick func(), icons ...vectorIcon) ui.Element {
	fg, hoverBg, pressedBg := p.TextSecondary, p.BgHover, p.BgPressed
	if danger {
		fg = p.Removed
		hoverBg = p.DangerBg
	}
	btn := ui.ButtonBase().
		Style(
			s.Height(max(18, p.SearchHeight-6)),
			s.MinWidth(18),
			s.Padding(0, 4),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusSm),
			s.TextColor(fg),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(pressedBg)),
			s.Disabled(
				s.TextColor(p.TextMuted),
				s.Cursor(s.CursorDefault),
				s.Background(s.Transparent),
			),
			miniActionTransition(),
		)
	if tooltip != "" {
		btn = btn.Tooltip(tooltip).Label(tooltip)
	}
	if onClick != nil {
		btn = btn.OnClick(onClick)
	}
	return btn.Children(func() {
		if len(icons) > 0 {
			icons[0](fg)
			return
		}
		ui.Text(label).Style(
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Semibold),
			s.SingleLine(true),
		)
	})
}

func splitDirBase(rel string) (dir, base string) {
	return app.SplitDirBase(rel)
}
