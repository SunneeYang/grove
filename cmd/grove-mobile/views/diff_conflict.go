package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func mobileConflictCode(c mobile.Change, conflict *model.ConflictDiff) string {
	var rawCandidates []string
	if conflict != nil {
		rawCandidates = append(rawCandidates, conflict.Code)
	}
	if c.Unstaged != nil {
		rawCandidates = append(rawCandidates, c.Unstaged.ConflictCode, c.Unstaged.Status)
	}
	for _, raw := range rawCandidates {
		code := strings.ToUpper(strings.TrimSpace(raw))
		switch code {
		case "UU", "AA", "DU", "UD", "DD", "AU", "UA":
			return code
		}
	}
	if c.Unstaged != nil && strings.Contains(strings.ToUpper(c.Unstaged.Status), "U") {
		return "U"
	}
	return ""
}

func mobileConflictAbsence(code string, conflict *model.ConflictDiff) (oursAbsent, theirsAbsent, known bool) {
	if conflict != nil {
		return conflict.Ours.Absent, conflict.Theirs.Absent, true
	}
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "UU", "AA":
		return false, false, true
	case "DU", "UA":
		return true, false, true
	case "UD", "AU":
		return false, true, true
	case "DD":
		return true, true, true
	default:
		return false, false, false
	}
}

func mobileConflictDescription(code string, isBinary bool) string {
	var desc string
	switch code {
	case "UU":
		desc = "Both modified"
	case "AA":
		desc = "Both added"
	case "DU":
		desc = "Deleted by us / Modified by them"
	case "UD":
		desc = "Modified by us / Deleted by them"
	case "DD":
		desc = "Both deleted"
	case "AU":
		desc = "Added by us / Deleted by them"
	case "UA":
		desc = "Deleted by us / Added by them"
	default:
		desc = "Unresolved conflict"
	}
	if isBinary {
		return "Binary · " + desc
	}
	return desc
}

func mobileConflictCodeColor(p theme.Palette, code string, isBinary bool) s.Color {
	if isBinary {
		return p.TextSecondary
	}
	switch code {
	case "DU", "UD", "DD", "AU", "UA":
		return p.Danger
	default:
		return p.Modified
	}
}

type mobileConflictActionMeta struct {
	title       string
	subtitle    string
	confirmVerb string
	consequence string
	danger      bool
}

func mobileConflictSideLabels(state mobile.State, conflict *model.ConflictDiff) (string, string) {
	ours, theirs := "Ours", "Theirs"
	if state.Operation.OursLabel != "" {
		ours = state.Operation.OursLabel
	}
	if state.Operation.TheirsLabel != "" {
		theirs = state.Operation.TheirsLabel
	}
	if conflict != nil {
		if conflict.Ours.Label != "" {
			ours = conflict.Ours.Label
		}
		if conflict.Theirs.Label != "" {
			theirs = conflict.Theirs.Label
		}
	}
	return ours, theirs
}

func mobileConflictAction(state mobile.State, filePath string, c mobile.Change, conflict *model.ConflictDiff, res model.ConflictResolution) mobileConflictActionMeta {
	code := mobileConflictCode(c, conflict)
	oursAbsent, theirsAbsent, known := mobileConflictAbsence(code, conflict)
	oursLabel, theirsLabel := mobileConflictSideLabels(state, conflict)

	switch res {
	case model.ConflictMarkResolved:
		if conflict != nil && conflict.WorkingMarkers == 0 {
			return mobileConflictActionMeta{
				title:       "Mark as Resolved",
				subtitle:    "No conflict markers detected · stage working copy",
				confirmVerb: "Mark Resolved",
				consequence: fmt.Sprintf("Stage %s as resolved.", filePath),
			}
		}
		sub := "Conflict markers could not be verified clean"
		if conflict != nil && conflict.WorkingMarkers > 0 {
			sub = fmt.Sprintf("%d conflict marker block(s) still present", conflict.WorkingMarkers)
		}
		return mobileConflictActionMeta{
			title:       "Stage with markers…",
			subtitle:    sub,
			confirmVerb: "Stage Anyway",
			consequence: fmt.Sprintf("%s. Staging %s now will mark it resolved as-is.", sub, filePath),
			danger:      true,
		}
	case model.ConflictOurs, model.ConflictTheirs:
		sideName, sideLabel, sideAbsent, otherAbsent, sideSHA := "Ours", oursLabel, oursAbsent, theirsAbsent, ""
		if res == model.ConflictTheirs {
			sideName, sideLabel, sideAbsent, otherAbsent = "Theirs", theirsLabel, theirsAbsent, oursAbsent
			if conflict != nil {
				sideSHA = conflict.Theirs.ShortSHA
			}
		} else if conflict != nil {
			sideSHA = conflict.Ours.ShortSHA
		}
		targetDesc := sideLabel
		if sideSHA != "" {
			targetDesc += " (" + sideSHA + ")"
		}
		if !known {
			return mobileConflictActionMeta{
				title:       fmt.Sprintf("Use %s…", sideName),
				subtitle:    targetDesc + " · stage metadata unavailable",
				confirmVerb: fmt.Sprintf("Use %s", sideName),
				consequence: fmt.Sprintf("Stage metadata is unavailable. Resolving %s with %s will replace or delete the file and stage it.", filePath, targetDesc),
				danger:      true,
			}
		}
		if sideAbsent {
			return mobileConflictActionMeta{
				title:       fmt.Sprintf("Delete file (%s)…", sideName),
				subtitle:    targetDesc + " deleted this file",
				confirmVerb: "Delete File",
				consequence: fmt.Sprintf("Delete %s from the working tree (%s deleted this file) and stage removal.", filePath, targetDesc),
				danger:      true,
			}
		}
		if otherAbsent {
			return mobileConflictActionMeta{
				title:       fmt.Sprintf("Keep modified (%s)…", sideName),
				subtitle:    targetDesc + " · keep file & stage",
				confirmVerb: fmt.Sprintf("Keep %s", sideName),
				consequence: fmt.Sprintf("Keep the %s version of %s in the working tree and stage it as resolved.", targetDesc, filePath),
			}
		}
		regionNote := ""
		if conflict != nil && len(conflict.Regions) > 0 {
			regionNote = fmt.Sprintf(" (all %d conflict region(s))", len(conflict.Regions))
		}
		return mobileConflictActionMeta{
			title:       fmt.Sprintf("Use %s…", sideName),
			subtitle:    targetDesc + " · replace entire file",
			confirmVerb: fmt.Sprintf("Use %s", sideName),
			consequence: fmt.Sprintf("Replace entire %s%s with %s and stage it as resolved.", filePath, regionNote, targetDesc),
		}
	}
	return mobileConflictActionMeta{title: "Resolve…", confirmVerb: "Resolve"}
}

func renderMobileConflictView(p theme.Palette, st *UIState, state mobile.State, hooks PlatformHooks, diff *model.FileDiff) {
	if st.LastConflictPath != state.File.Path {
		st.LastConflictPath = state.File.Path
		st.ConflictTab.Set(0) // Default to Summary on mobile!
	}

	c, _, _ := ChangeByPath(state.Changes, state.File.Path)
	var conflict *model.ConflictDiff
	if diff != nil && diff.Path == state.File.Path {
		conflict = diff.Conflict
	}
	code := mobileConflictCode(c, conflict)
	oursAbsent, theirsAbsent, _ := mobileConflictAbsence(code, conflict)
	oursLabel, theirsLabel := mobileConflictSideLabels(state, conflict)
	isBinary := (diff != nil && diff.IsBinary) || (c.Unstaged != nil && c.Unstaged.IsBinary) || (conflict != nil && (conflict.Ours.IsBinary || conflict.Theirs.IsBinary))

	// Pill tabs: Summary | Ours | Theirs (STRICTLY NO 3-Way / Base!).
	activeTab := st.ConflictTab.Get()
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 12), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		tabBtn := func(idx int, label string) {
			active := activeTab == idx
			bg, fg := p.BgControl, p.TextSecondary
			if active {
				bg, fg = p.AccentSubtle, p.Accent
			}
			ui.ButtonBase().Label("Conflict tab "+label).AccessSelected(active).OnClick(func() {
				hooks.selection()
				st.ConflictTab.Set(idx)
			}).Style(
				s.MinHeight(36), s.Grow(1), s.Padding(0, 10), s.Radius(8),
				s.Align(s.Center), s.Justify(s.Center), s.Background(bg),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
			})
		}
		tabBtn(0, "Summary")
		tabBtn(1, "Ours")
		tabBtn(2, "Theirs")
	})

	ui.ScrollView().TrackScroll(st.DiffScroll).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
		Children(func() {
			switch activeTab {
			case 1:
				renderMobileConflictSideCode(p, conflict, oursLabel, oursAbsent, isBinary, true)
			case 2:
				renderMobileConflictSideCode(p, conflict, theirsLabel, theirsAbsent, isBinary, false)
			default:
				renderMobileConflictSummary(p, state, c, conflict, code, oursLabel, theirsLabel, oursAbsent, theirsAbsent, isBinary)
			}
		})
}

func renderMobileConflictSummary(
	p theme.Palette,
	state mobile.State,
	c mobile.Change,
	conflict *model.ConflictDiff,
	code, oursLabel, theirsLabel string,
	oursAbsent, theirsAbsent, isBinary bool,
) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 12), s.Gap(10)).Children(func() {
		// Conflict status & Marker Guard card
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(12, 12), s.Gap(6), s.Radius(10),
			s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				badge := code
				if isBinary {
					badge = "BIN"
				} else if badge == "" {
					badge = "U"
				}
				pillBadge(p, badge, mobileConflictCodeColor(p, code, isBinary), p.BgControl)
				ui.Text(mobileConflictDescription(code, isBinary)).Style(
					s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
				)
			})
			markerText, markerCol := "Conflict markers unverified", p.Modified
			if conflict != nil {
				switch {
				case conflict.WorkingMarkers == 0:
					markerText, markerCol = "No conflict markers detected in working copy", p.Added
				case conflict.WorkingMarkers > 0:
					markerText, markerCol = fmt.Sprintf("%d conflict marker block(s) remaining in working copy", conflict.WorkingMarkers), p.Modified
				}
			}
			ui.Text(markerText).Style(s.FontSize(12), s.TextColor(markerCol))
			if conflict != nil && len(conflict.Regions) > 0 {
				ui.Text(fmt.Sprintf("%d conflict region(s)", len(conflict.Regions))).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
			}
			if conflict != nil && conflict.TooLarge {
				ui.Text("File exceeds inline preview size limit.").Style(s.FontSize(12), s.TextColor(p.Modified))
			}
		})

		sideCard := func(sideTitle, label, sha string, byteSize int64, absent bool, accent s.Color, meta mobileConflictActionMeta) {
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(12, 12), s.Gap(4), s.Radius(10),
				s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
			).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(accent), s.NoShrink(true))
					ui.Text(sideTitle+": "+label).Style(
						s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
				})
				rev := sha
				if absent {
					rev = "Deleted on this side"
				} else if rev == "" {
					rev = "—"
				}
				sizeStr := FormatBytes(byteSize)
				if absent {
					sizeStr = "Deleted"
				}
				ui.Text(fmt.Sprintf("Revision: %s · Size: %s", rev, sizeStr)).Style(
					s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary),
				)
				ui.Text("Outcome: "+meta.subtitle).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			})
		}

		oursSHA, theirsSHA := "", ""
		var oursBytes, theirsBytes int64
		if conflict != nil {
			oursSHA, oursBytes = conflict.Ours.ShortSHA, conflict.Ours.ByteSize
			theirsSHA, theirsBytes = conflict.Theirs.ShortSHA, conflict.Theirs.ByteSize
		}
		oursMeta := mobileConflictAction(state, state.File.Path, c, conflict, model.ConflictOurs)
		theirsMeta := mobileConflictAction(state, state.File.Path, c, conflict, model.ConflictTheirs)
		sideCard("Ours", oursLabel, oursSHA, oursBytes, oursAbsent, p.SynType, oursMeta)
		sideCard("Theirs", theirsLabel, theirsSHA, theirsBytes, theirsAbsent, p.SynFunction, theirsMeta)
	})
}

func renderMobileConflictSideCode(p theme.Palette, conflict *model.ConflictDiff, label string, absent, isBinary, isOurs bool) {
	if absent {
		emptyState(p, icWarn, "Deleted on "+label, "This file does not exist on "+label+". Choosing this side deletes the file.")
		return
	}
	if isBinary {
		emptyState(p, icFile, "Binary file on "+label, "Inline text preview is unavailable for binary conflicts.")
		return
	}
	if conflict == nil || conflict.TooLarge || conflict.SummaryOnly || len(conflict.Rows) == 0 {
		emptyState(p, icFile, "Preview unavailable", "Use Summary or Resolve file… below to choose a resolution.")
		return
	}
	accentBg := p.AccentSubtle
	if !isOurs {
		accentBg = p.BannerWarnBg
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0)).Children(func() {
		for _, row := range conflict.Rows {
			cell := row.Ours
			if !isOurs {
				cell = row.Theirs
			}
			if cell == nil || cell.Spacer {
				continue
			}
			rowBg := s.Transparent
			if row.Kind == "conflict" {
				rowBg = accentBg
			}
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(2, 10), s.Gap(8), s.Background(rowBg),
			).Children(func() {
				ln := ""
				if cell.LineNum > 0 {
					ln = fmt.Sprintf("%4d", cell.LineNum)
				}
				ui.Text(ln).Style(
					s.Width(34), s.Font(theme.FontMono), s.FontSize(11),
					s.TextColor(p.TextMuted), s.NoShrink(true),
				)
				ui.Text(cell.Text).Style(
					s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(12),
					s.TextColor(p.TextPrimary),
				)
			})
		}
	})
}
