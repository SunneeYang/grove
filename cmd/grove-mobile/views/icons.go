package views

import (
	"fmt"
	"strings"

	"grove/internal/app"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type vecIcon struct {
	svg *ui.SVG
}

func parseVec24(pathData string, strokeWidth float32) vecIcon {
	if strokeWidth <= 0 {
		strokeWidth = 1.5
	}
	doc := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="%g" stroke-linecap="round" stroke-linejoin="round"><path d="%s"/></svg>`,
		strokeWidth, pathData,
	)
	return vecIcon{svg: ui.MustParseSVG([]byte(doc))}
}

func (ic vecIcon) at(size float32, color s.Color) ui.Element {
	return ui.Icon(ic.svg).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(color))
}

// 1.25px-style linear vector icons aligned with cmd/grove-gui/views/icons.go & DESIGN_MOBILE.md §3.4.
var (
	icHostMac        = parseVec24("M4 5h16v13H4z M2 20h20", 1.6)
	icHostLinux      = parseVec24("M3 4h18v16H3z M7 9l3 3-3 3m6 0h4", 1.6)
	icHostWindows    = parseVec24("M3 4h8v7H3z M14 4h7v7h-7z M3 14h8v7H3z M14 14h7v7h-7z", 1.6)
	icRepoFolder     = parseVec24("M2 6q0-2 2-2h5l2.8 3H20q2 0 2 2v9q0 2-2 2H4q-2 0-2-2z", 1.6)
	icWorktree       = parseVec24("M5 4v13q0 2 2 2h7 M5 7h9 M14 4h6v6h-6z M14 16h6v6h-6z", 1.6)
	icBranch         = parseVec24("M6 3v12 M9 17q9 0 9-8 M9 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M21 6a3 3 0 1 1-6 0 3 3 0 1 1 6 0", 1.6)
	icTabRepos       = parseVec24("M5 18V5q0-2 2-2h12v14H7a2 2 0 0 0 0 4h12v-4 M9 3v14", 1.65)
	icTabChanges     = parseVec24("M4 3h16v18H4z M9 8h6 M12 5.5v5 M9 16h6", 1.65)
	icTabHistory     = parseVec24("M6 8v8 M18 8v2q0 3-4 3h-4q-4 0-4 3 M9 5a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M9 19a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M21 5a3 3 0 1 1-6 0 3 3 0 1 1 6 0", 1.65)
	icTabHosts       = parseVec24("M21 15q0 2-2 2H5q-2 0-2-2V6q0-2 2-2h14q2 0 2 2Z M8 21h8m-4-4v4", 1.65)
	icSearch         = parseVec24("M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0 M15 15l6 6", 1.65)
	icRefresh        = parseVec24("M20 9a8.5 8.5 0 1 0-.5 7M20 3v6h-6", 1.65)
	icSync           = parseVec24("M7 19V5L3 9m4-4 4 4m6-4v14l-4-4m4 4 4-4", 1.65)
	icFetch          = parseVec24("M12 3v12m-5-5 5 5 5-5 M4 16v4h16v-4", 1.65)
	icPull           = parseVec24("M12 4v16m-7-7 7 7 7-7", 1.65)
	icPush           = parseVec24("M12 20V4m-7 7 7-7 7 7", 1.65)
	icBackChevron    = parseVec24("M15 5l-7 7 7 7", 1.75)
	icRightChevron   = parseVec24("M9 5l7 7-7 7", 1.75)
	icDownChevron    = parseVec24("M5 9l7 7 7-7", 1.75)
	icUpChevron      = parseVec24("M5 15l7-7 7 7", 1.75)
	icUpDown         = parseVec24("M7 9l5-5 5 5 M7 15l5 5 5-5", 1.7)
	icRemoteGlobe    = parseVec24("M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18 M3.4 12h17.2 M12 3c2.8 3 2.8 15 0 18c-2.8-3-2.8-15 0-18", 1.6)
	icMenu           = parseVec24("M4 7h16 M4 12h16 M4 17h16", 1.75)
	icStash          = parseVec24("M4 7h16v12H4z M2 4h20v3H2z M9 12h6", 1.6)
	icSettings       = parseVec24("M4 6h16 M4 12h16 M4 18h16 M9 4v4 M15 10v4 M11 16v4", 1.65)
	icClose          = parseVec24("M6 6l12 12M6 18 18 6", 1.75)
	icPlus           = parseVec24("M12 5v14M5 12h14", 1.75)
	icMinus          = parseVec24("M5 12h14", 1.75)
	icCheck          = parseVec24("M4 12l5 5L20 6", 1.85)
	icCheckCircle    = parseVec24("M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18 M8 12.2l2.8 2.8L16.2 9.5", 1.7)
	icCommit         = parseVec24("M2 12h5m10 0h5 M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0", 1.65)
	icMore           = parseVec24("M5 12h.01M12 12h.01M19 12h.01", 3.4)
	icExpandCanvas   = parseVec24("M4 10V4h6m4 0h6v6m0 4v6h-6m-4 0H4v-6", 1.65)
	icCollapseCanvas = parseVec24("M10 4v6H4m16 0h-6V4m0 16v-6h6M4 14h6v6", 1.65)
	icQRScan         = parseVec24("M3 8V3h5m8 0h5v5m0 8v5h-5m-8 0H3v-5 M4 12h16 M8 8h2m4 8h2", 1.65)
	icShieldCheck    = parseVec24("M12 2l8 3v6q0 7-8 11-8-4-8-11V5z M8 12l3 3 5-6", 1.65)
	icFile           = parseVec24("M5 2h9l5 5v15H5z M14 2v6h5 M9 13h6m-6 4h5", 1.6)
	icPin            = parseVec24("M8 3h8l-1 6 3 3H6l3-3z M12 12v9", 1.6)
	icTrash          = parseVec24("M4 7h16 M9 7V4h6v3 M6 7l1 13h10l1-13 M10 11v6 M14 11v6", 1.6)
	icWarn           = parseVec24("M12 3L21 20H3z M12 9v5 M12 17h.01", 1.65)
	icSun            = parseVec24("M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5", 1.6)
	icMoon           = parseVec24("M20 15a9 9 0 0 1-11-11A9 9 0 1 0 20 15Z", 1.6)
	icCopy           = parseVec24("M9 9h11v11H9z M4 15V4h11", 1.6)
	icLock           = parseVec24("M6 11h12v9H6z M8 11V8a4 4 0 0 1 8 0v3", 1.6)
	icStar           = parseVec24("M12 2l3.1 6.3 6.9 1-5 4.9 1.2 6.8L12 17.8 5.8 21 7 14.2 2 9.3l6.9-1z", 1.6)
)

func hostIcon(osName string, kind app.HostKind) vecIcon {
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
