package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type vectorIcon func(s.Color) ui.Element

type scaledIcon struct {
	width, height float32
	path          *ui.SVG
}

func makeIcon(width, height float32, data string) scaledIcon {
	doc := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="0 0 %g %g" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round"><path d="%s"/></svg>`,
		width, height, width, height, data,
	)
	return scaledIcon{
		width:  width,
		height: height,
		path:   ui.MustParseSVG([]byte(doc)),
	}
}

func (ic scaledIcon) at(size float32, color s.Color) ui.Element {
	scale := size / max(ic.width, ic.height)
	w, h := ic.width*scale, ic.height*scale
	return ui.Icon(ic.path).Style(s.Width(w), s.Height(h), s.NoShrink(true), s.TextColor(color))
}

func (ic scaledIcon) fixed() vectorIcon {
	return func(color s.Color) ui.Element {
		return ui.Icon(ic.path).Style(s.Width(ic.width), s.Height(ic.height), s.NoShrink(true), s.TextColor(color))
	}
}

func lineIcon(width, height float32, data string) vectorIcon {
	return makeIcon(width, height, data).fixed()
}

var (
	icDown     = makeIcon(10, 10, "M2 3.5 L5 6.5 L8 3.5")
	icUpDown   = makeIcon(10, 12, "M2.5 4.2 L5 1.8 L7.5 4.2 M2.5 7.8 L5 10.2 L7.5 7.8")
	icRefresh  = makeIcon(13, 13, "M11 5 A4.7 4.7 0 1 0 11 8.5 M11.3 1.8 V5.2 H7.9")
	icFetch    = makeIcon(12, 12, "M6 1.3 V7.1 M3.8 5 L6 7.2 L8.2 5 M2 8.2 V10.5 H10 V8.2")
	icPull     = makeIcon(12, 12, "M6 1.5 V10 M2.8 6.8 L6 10 L9.2 6.8")
	icPush     = makeIcon(12, 12, "M6 10.5 V2 M2.8 5.2 L6 2 L9.2 5.2")
	icStash    = makeIcon(12, 12, "M1 2 H11 V4.3 H1 Z M2.2 4.3 V10.4 H9.8 V4.3 M4.7 6.6 H7.3")
	icExternal = makeIcon(12, 12, "M5 2 H1.7 V10.3 H10 V6.8 M7.1 1.6 H10.6 V5.1 M10.6 1.6 L5.6 6.6")
	icStop     = makeIcon(10, 10, "M2 2 H8 V8 H2 Z")

	icRepoFolder = makeIcon(13, 12, "M1 3 Q1 2 2 2 H5 L6.5 3.7 H11 Q12 3.7 12 4.7 V9.5 Q12 10.5 11 10.5 H2 Q1 10.5 1 9.5 Z")
	icTreeView   = makeIcon(12, 12, "M1.5 2.5 H6.5 M3 2.5 V9.5 M3 6 H10.5 M3 9.5 H8.5")

	icHostMac     = makeIcon(13, 13, "M2 3 H11 V9 H2 Z M1 10.5 H12")
	icHostWindows = makeIcon(13, 13, "M2 2.5 H6 V6 H2 Z M7 2.5 H11 V6 H7 Z M2 7 H6 V10.5 H2 Z M7 7 H11 V10.5 H7 Z")
	icHostLinux   = makeIcon(13, 13, "M1.8 2.5 H11.2 V10.5 H1.8 Z M4 5.2 L5.8 6.7 L4 8.2 M6.8 8.2 H9")
	icRemoteGlobe = makeIcon(13, 13, "M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M1.8 6.5 H11.2 M6.5 1.5 C8.2 3.2 8.2 9.8 6.5 11.5 C4.8 9.8 4.8 3.2 6.5 1.5")
	icCopy        = makeIcon(12, 12, "M4.2 4.2 H10 V10 H4.2 Z M2 7.8 V2 H7.8")
	icShieldCheck = makeIcon(12, 12, "M6 1.5 L10 3 V6.3 C10 8.6 8.2 10.1 6 10.8 C3.8 10.1 2 8.6 2 6.3 V3 Z M4.3 6.2 L5.6 7.5 L8 4.8")
	icLink        = makeIcon(12, 12, "M5 7.5 L7 5.5 M4.8 8.8 L3.6 10 A2 2 0 1 1 0.8 7.2 L2 6 M7.2 3.2 L8.4 2 A2 2 0 1 1 11.2 4.8 L10 6")
	icPin         = makeIcon(12, 12, "M4 2 H8 L7.4 5.5 L9.4 7.5 H2.6 L4.6 5.5 Z M6 7.5 V10.8")
	icSortActive  = makeIcon(12, 12, "M2 3 H7 M2 6 H5.5 M2 9 H4.5 M9 2.5 V9.5 M7.3 4.2 L9 2.5 L10.7 4.2")
	icCollapseAll = makeIcon(12, 12, "M3.5 2.5 L6 5 L8.5 2.5 M3.5 9.5 L6 7 L8.5 9.5")
	icExpandAll   = makeIcon(12, 12, "M3.5 4.8 L6 2.3 L8.5 4.8 M3.5 7.2 L6 9.7 L8.5 7.2")
	icEyeOff      = makeIcon(12, 12, "M1.6 6 C2.9 3.7 4.4 2.8 6 2.8 C7.6 2.8 9.1 3.7 10.4 6 C9.1 8.3 7.6 9.2 6 9.2 C4.4 9.2 2.9 8.3 1.6 6 Z M2 10 L10 2")

	vecHostMac      = icHostMac.fixed()
	vecHostWindows  = icHostWindows.fixed()
	vecHostLinux    = icHostLinux.fixed()
	vecRemoteGlobe  = icRemoteGlobe.fixed()
	vecCopy         = icCopy.fixed()
	vecShieldCheck  = icShieldCheck.fixed()
	vecLink         = icLink.fixed()
	vecPin          = icPin.fixed()
	vecSortActive   = icSortActive.fixed()
	vecCollapseAll  = icCollapseAll.fixed()
	vecExpandAll    = icExpandAll.fixed()
	vecEyeOff       = icEyeOff.fixed()
	vecRepoFolder   = icRepoFolder.fixed()
	vecLocalChanges = lineIcon(13, 13, "M3 1 H7.5 L10.5 4 V12 H3 Z M7.5 1 V4 H10.5 M5.2 6.6 H8.2 M5.2 9.2 H8.2")
	vecAllCommits   = lineIcon(13, 13, "M1 6.5 H4 M9 6.5 H12 M9 6.5 C9 9.8 4 9.8 4 6.5 C4 3.2 9 3.2 9 6.5 Z")
	vecRight        = lineIcon(10, 10, "M3.5 2 L6.5 5 L3.5 8")
	vecDown         = icDown.fixed()
	vecUpDown       = icUpDown.fixed()
	vecRefresh      = icRefresh.fixed()
	vecFetch        = icFetch.fixed()
	vecPull         = icPull.fixed()
	vecPush         = icPush.fixed()
	vecStash        = icStash.fixed()
	vecExternal     = icExternal.fixed()
	vecSearch       = lineIcon(13, 13, "M9 5.5 A3.5 3.5 0 1 1 2 5.5 A3.5 3.5 0 1 1 9 5.5 Z M8 8 L11.5 11.5")
	vecStop         = icStop.fixed()
	vecClose        = lineIcon(10, 10, "M2 2 L8 8 M8 2 L2 8")
	vecCheck        = lineIcon(10, 10, "M1.5 5.2 L3.8 7.5 L8.6 2.8")
	vecCheckCircle  = lineIcon(13, 13, "M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M4.1 6.6 L5.8 8.3 L9.1 4.9")
	vecTreeView     = icTreeView.fixed()
	vecFlatView     = lineIcon(12, 12, "M1.5 2.5 H10.5 M1.5 6 H10.5 M1.5 9.5 H10.5")
	vecWarnTriangle = lineIcon(12, 12, "M6 1.5 L10.9 10.5 H1.1 Z M6 4.5 V7 M6 8.6 V8.7")
	vecPlus         = lineIcon(10, 10, "M5 2 V8 M2 5 H8")
	vecMinus        = lineIcon(10, 10, "M2 5 H8")
	vecArrowUp      = lineIcon(10, 10, "M5 8 V2 M2.5 4.5 L5 2 L7.5 4.5")
	vecArrowDown    = lineIcon(10, 10, "M5 2 V8 M2.5 5.5 L5 8 L7.5 5.5")
	vecGrip         = lineIcon(10, 11, "M3.5 2.5 V2.6 M6.5 2.5 V2.6 M3.5 5.5 V5.6 M6.5 5.5 V5.6 M3.5 8.5 V8.6 M6.5 8.5 V8.6")
	vecTag          = lineIcon(12, 12, "M2 2 H6.2 L10.6 6.4 L6.4 10.6 L2 6.2 Z M4.5 4.5 V4.6")
	vecTrash        = lineIcon(12, 12, "M2 3.4 H10 M4.4 3.4 V2.2 H7.6 V3.4 M3.2 3.4 L3.7 10.2 H8.3 L8.8 3.4 M5.1 5.5 V8.4 M6.9 5.5 V8.4")
	vecReset        = lineIcon(12, 12, "M2.6 5.2 A4.2 4.2 0 1 1 3.2 8.7 M2.2 2.4 V5.4 H5.2")
	vecKey          = lineIcon(12, 12, "M6.2 6 A2.2 2.2 0 1 1 1.8 6 A2.2 2.2 0 1 1 6.2 6 M6.2 6 H10.8 V7.8 M8.8 6 V7.4")

	vecIgnoreWhitespace = lineIcon(13, 13, "M2.2 7.5 V9.6 H10.8 V7.5")
	vecInvisibles       = lineIcon(13, 13, "M10.2 2.5 H6.2 C4.2 2.5 3.6 3.7 3.6 5 C3.6 6.3 4.2 7.5 6.2 7.5 H7.2 M7.2 2.5 V10.8 M9.6 2.5 V10.8")
	vecWordWrap         = lineIcon(13, 13, "M2 2.8 H11 M2 6.2 H8.6 A2 2 0 0 1 8.6 10.2 H5.6 M7.3 8.6 L5.6 10.2 L7.3 11.8")
	vecContextLess      = lineIcon(14, 13, "M1.6 6.5 H5.6 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4")
	vecContextMore      = lineIcon(14, 13, "M1.6 6.5 H5.6 M3.6 4.5 V8.5 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4")
	vecContextFull      = lineIcon(14, 13, "M3.6 2.4 V10.6 M1.9 4.1 L3.6 2.4 L5.3 4.1 M1.9 8.9 L3.6 10.6 L5.3 8.9 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4")
	vecSideBySide       = lineIcon(13, 13, "M2 2.5 H11 V10.5 H2 Z M6.5 2.5 V10.5")
	vecMore             = lineIcon(12, 12, "M2.5 6 H2.6 M6 6 H6.1 M9.5 6 H9.6")
	vecLock             = lineIcon(12, 12, "M2.5 5.5 H9.5 V10.5 H2.5 Z M4 5.5 V3.8 A2 2 0 0 1 8 3.8 V5.5")
)

func vecBranch(color s.Color) ui.Element { return scaledBranchIcon(12, color) }

func hostOSIcon(osName string, kind app.HostKind) vectorIcon {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "windows":
		return vecHostWindows
	case "linux":
		return vecHostLinux
	case "darwin", "macos":
		return vecHostMac
	default:
		if kind == app.HostKindSSH {
			return vecHostLinux
		}
		return vecHostMac
	}
}

func vecChevron(open bool, color s.Color) ui.Element {
	if open {
		return vecDown(color)
	}
	return vecRight(color)
}

func vecCircle(filled bool, color s.Color) ui.Element {
	return ui.Box().Style(s.Width(12), s.Height(10), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		circle := ui.Rect{X: r.X + (r.W-8)/2, Y: r.Y + (r.H-8)/2, W: 8, H: 8}
		if filled {
			p.Fill(circle, color, 4)
			return
		}
		p.Border(circle, color, 1.25, 4)
	})
}

var branchIconSVG = ui.MustParseSVG([]byte(
	`<svg xmlns="http://www.w3.org/2000/svg" width="11" height="10" viewBox="0 0 11 10">` +
		`<path d="M3 2 V8 M3 6 C3 4 8 5 8 2" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round"/>` +
		`<circle cx="3" cy="2" r="1.1" fill="currentColor"/>` +
		`<circle cx="3" cy="8" r="1.1" fill="currentColor"/>` +
		`<circle cx="8" cy="2" r="1.1" fill="currentColor"/>` +
		`</svg>`,
))

func scaledBranchIcon(size float32, color s.Color) ui.Element {
	scale := size / 11
	w, h := 11*scale, 10*scale
	return ui.Icon(branchIconSVG).Style(s.Width(w), s.Height(h), s.NoShrink(true), s.TextColor(color))
}

func vecMerge(color s.Color) ui.Element {
	return ui.Box().Style(s.Width(13), s.Height(13), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Transform(ui.Translation(r.X, r.Y), func() {
			var path ui.Path
			path.Cap(ui.RoundCap).Join(ui.RoundJoin)
			path.MoveTo(3.5, 2.5).LineTo(3.5, 10.5)
			path.MoveTo(9.5, 9.5).CubeTo(9.5, 5.5, 3.5, 6.2, 3.5, 2.5)
			p.StrokePath(&path, 1.25, color)
			for _, dot := range []ui.Point{{X: 3.5, Y: 2.5}, {X: 3.5, Y: 10.5}, {X: 9.5, Y: 9.5}} {
				p.Fill(ui.Rect{X: dot.X - 1.25, Y: dot.Y - 1.25, W: 2.5, H: 2.5}, color, 1.25)
			}
		})
	})
}

func vecRebase(color s.Color) ui.Element {
	return ui.Box().Style(s.Width(13), s.Height(13), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Transform(ui.Translation(r.X, r.Y), func() {
			var path ui.Path
			path.Cap(ui.RoundCap).Join(ui.RoundJoin)
			path.MoveTo(3.5, 2.5).LineTo(3.5, 10.5)
			path.MoveTo(9.5, 9.5).CubeTo(10.5, 6.5, 9.2, 3.8, 6.2, 2.8)
			path.MoveTo(7.8, 1.8).LineTo(5.9, 2.7).LineTo(7.0, 4.4)
			p.StrokePath(&path, 1.25, color)
			for _, dot := range []ui.Point{{X: 3.5, Y: 2.5}, {X: 3.5, Y: 6.5}, {X: 3.5, Y: 10.5}, {X: 9.5, Y: 9.5}} {
				p.Fill(ui.Rect{X: dot.X - 1.15, Y: dot.Y - 1.15, W: 2.3, H: 2.3}, color, 1.15)
			}
		})
	})
}

var (
	heroPine      = ui.MustParsePath("M15 3 L5 32 H25 Z")
	companionPine = ui.MustParsePath("M35 12 L27 32 H43 Z")
	groveGround   = ui.MustParsePath("M15 32 V42 M35 32 V42 M5 42 H43").Cap(ui.RoundCap)
)

func groveWatermark(p theme.Palette) ui.Element {
	return ui.Box().Style(s.Width(48), s.Height(48), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Transform(ui.Translation(r.X, r.Y), func() {
			painter.FillPath(heroPine, p.TextPrimary.Alpha(.08))
			painter.FillPath(companionPine, p.Accent.Alpha(.08))
			painter.StrokePath(heroPine, 1.25, p.TextPrimary.Alpha(.15))
			painter.StrokePath(companionPine, 1.25, p.Accent.Alpha(.18))
			painter.StrokePath(groveGround, 1.5, p.TextPrimary.Alpha(.15))
		})
	})
}

var icSliders = makeIcon(12, 12, "M1.5 3 H4.5 M6.5 3 H10.5 M4.5 1.8 V4.2 M1.5 6 H7.5 M9.5 6 H10.5 M7.5 4.8 V7.2 M1.5 9 H3.5 M5.5 9 H10.5 M3.5 7.8 V10.2")

func hostOSScaledIcon(osName string, kind app.HostKind) scaledIcon {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "windows":
		return icHostWindows
	case "linux":
		return icHostLinux
	case "darwin", "macos":
		return icHostMac
	default:
		if kind == app.HostKindSSH {
			return icHostLinux
		}
		return icHostMac
	}
}
