package main

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"grove/internal/core/diff"
	"grove/internal/core/model"
)

func tuiConflictCode(f model.FileChange, c *model.ConflictDiff) string {
	for _, raw := range []string{
		func() string {
			if c != nil {
				return c.Code
			}
			return ""
		}(),
		f.ConflictCode,
		f.Status,
	} {
		code := strings.ToUpper(strings.TrimSpace(raw))
		switch code {
		case "UU", "AA", "DU", "UD", "DD", "AU", "UA":
			return code
		}
	}
	if strings.Contains(strings.ToUpper(f.Status), "U") {
		return "U"
	}
	return ""
}

func tuiConflictAbsence(code string, c *model.ConflictDiff) (oursAbsent, theirsAbsent, known bool) {
	if c != nil {
		return c.Ours.Absent, c.Theirs.Absent, true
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

func tuiConflictDescription(code string, isBinary bool) string {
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

func (s Styles) renderConflictCode(f model.FileChange, c *model.ConflictDiff) string {
	code := tuiConflictCode(f, c)
	if f.IsBinary || (c != nil && (c.Ours.IsBinary || c.Theirs.IsBinary)) {
		return s.RowSpace.Bold(true).Foreground(tuiTextSecondary).Render("BN")
	}
	if code == "" {
		code = "U"
	}
	fg := tuiModified
	switch code {
	case "DU", "UD", "DD", "AU", "UA":
		fg = tuiRemoved
	}
	return s.RowSpace.Bold(true).Foreground(fg).Render(code)
}

func (m *app) isSelectedFileConflicted() (model.FileChange, bool) {
	if m.stage.mode != stageChanges {
		return model.FileChange{}, false
	}
	f, ok := m.stage.file()
	if !ok || !m.isConflictedFile(f) {
		return model.FileChange{}, false
	}
	return f, true
}

func (m *app) showConflictView() bool {
	s := &m.stage
	if s.patchErr != nil || s.patchBusy {
		return false
	}
	if _, ok := m.isSelectedFileConflicted(); !ok {
		return false
	}
	return s.patch.Conflict != nil || s.patch.Status == "U"
}

func (m *app) canShowConflictTwoWay() bool {
	c := m.stage.patch.Conflict
	if c == nil || c.SummaryOnly || c.TooLarge || m.stage.patch.IsBinary || c.Ours.IsBinary || c.Theirs.IsBinary {
		return false
	}
	if c.Ours.Absent && c.Theirs.Absent {
		return false
	}
	return len(c.Rows) > 0
}

func (m *app) conflictSideLabels(c *model.ConflictDiff) (string, string) {
	ours := "Ours"
	theirs := "Theirs"
	if m.data.op.OursLabel != "" {
		ours = m.data.op.OursLabel
	}
	if m.data.op.TheirsLabel != "" {
		theirs = m.data.op.TheirsLabel
	}
	if c != nil {
		if c.Ours.Label != "" {
			ours = c.Ours.Label
		}
		if c.Theirs.Label != "" {
			theirs = c.Theirs.Label
		}
	}
	return ours, theirs
}

func (m *app) conflictActionPrompt(file model.FileChange, resolution model.ConflictResolution) (title, desc string, destructive bool, skipConfirm bool) {
	var c *model.ConflictDiff
	if m.stage.patch.Path == file.Path {
		c = m.stage.patch.Conflict
	}
	code := tuiConflictCode(file, c)
	oursAbsent, theirsAbsent, known := tuiConflictAbsence(code, c)
	oursLabel, theirsLabel := m.conflictSideLabels(c)

	switch resolution {
	case model.ConflictMarkResolved:
		if c != nil && c.WorkingMarkers == 0 {
			return "", "", false, true
		}
		if c != nil && c.WorkingMarkers > 0 {
			return "Stage with conflict markers?",
				fmt.Sprintf("%d conflict marker block(s) remain in %s. Stage as-is and mark resolved?", c.WorkingMarkers, file.Path),
				true, false
		}
		return "Stage file without verified clean markers?",
			fmt.Sprintf("Working copy markers in %s could not be verified clean. Stage as-is and mark resolved?", file.Path),
			true, false
	case model.ConflictOurs, model.ConflictTheirs:
		sideName, sideLabel, sideAbsent, otherAbsent, sideSHA := "Ours", oursLabel, oursAbsent, theirsAbsent, ""
		if resolution == model.ConflictTheirs {
			sideName, sideLabel, sideAbsent, otherAbsent = "Theirs", theirsLabel, theirsAbsent, oursAbsent
			if c != nil {
				sideSHA = c.Theirs.ShortSHA
			}
		} else if c != nil {
			sideSHA = c.Ours.ShortSHA
		}
		targetInfo := sideLabel
		if sideSHA != "" {
			targetInfo += " (" + sideSHA + ")"
		}
		if !known {
			return fmt.Sprintf("Resolve with %s?", sideName),
				fmt.Sprintf("Stage metadata unavailable. Resolving %s with %s will replace or delete the file and stage it.", file.Path, targetInfo),
				true, false
		}
		if sideAbsent {
			return fmt.Sprintf("Delete %s?", file.Path),
				fmt.Sprintf("Delete %s from working tree (%s deleted this file) and stage removal?", file.Path, targetInfo),
				true, false
		}
		if otherAbsent {
			return fmt.Sprintf("Keep %s version?", sideName),
				fmt.Sprintf("Keep %s version of %s in working tree and stage as resolved?", targetInfo, file.Path),
				false, false
		}
		regionNote := ""
		if c != nil && len(c.Regions) > 0 {
			regionNote = fmt.Sprintf(" (all %d conflict region(s))", len(c.Regions))
		}
		return fmt.Sprintf("Use %s for entire file?", sideName),
			fmt.Sprintf("Replace entire %s%s with %s and stage as resolved?", file.Path, regionNote, targetInfo),
			false, false
	}
	return "Resolve conflict?", "Resolve " + file.Path + "?", false, false
}

func (m *app) promptResolveConflict(file model.FileChange, resolution model.ConflictResolution) tea.Cmd {
	if file.Path == "" || m.activeBusy() != "" {
		return nil
	}
	title, desc, destructive, skipConfirm := m.conflictActionPrompt(file, resolution)
	if skipConfirm {
		return m.resolveConflict(file, resolution, false)
	}
	activeSvc := m.activeServices()
	if activeSvc == nil || activeSvc.Branch == nil || activeSvc.Diff == nil {
		return nil
	}
	branchSvc, diffSvc, target, filePath := activeSvc.Branch, activeSvc.Diff, m.active.target(), file.Path
	expOpKind, expOpInProgress, expOpSHA := m.data.op.Kind, m.data.op.InProgress, m.data.op.CurrentSHA
	var expConflict *model.ConflictDiff
	if m.stage.patch.Path == file.Path {
		expConflict = m.stage.patch.Conflict
	}
	expCode := tuiConflictCode(file, expConflict)
	expOursOID, expTheirsOID := "", ""
	if expConflict != nil {
		expOursOID = expConflict.Ours.BlobOID
		expTheirsOID = expConflict.Theirs.BlobOID
	}

	m.stage.wantFile = file
	done := "Marked conflict resolved"
	switch resolution {
	case model.ConflictOurs:
		done = "Resolved with ours"
	case model.ConflictTheirs:
		done = "Resolved with theirs"
	}
	m.openConfirm(title, desc, destructive, "", func(ctx context.Context, _ bool) (string, error) {
		liveOp, opErr := branchSvc.OperationState(ctx, target)
		if opErr != nil {
			return "", fmt.Errorf("verify operation state: %w", opErr)
		}
		if liveOp.Kind != expOpKind || liveOp.InProgress != expOpInProgress || liveOp.CurrentSHA != expOpSHA {
			return "", fmt.Errorf("conflict state changed; refreshed — please review again")
		}
		liveDiff, diffErr := diffSvc.GetFileDiff(ctx, target, filePath, diff.DiffOptions{
			KnownStatus: "U",
			Highlight:   false,
		})
		if diffErr != nil {
			return "", fmt.Errorf("verify conflict state for %s: %w", filePath, diffErr)
		}
		if liveDiff.Conflict == nil {
			return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
		}
		if expCode != "" && expCode != "U" && !strings.EqualFold(liveDiff.Conflict.Code, expCode) {
			return "", fmt.Errorf("conflict state changed for %s (%s -> %s); refreshed — please review again", filePath, expCode, liveDiff.Conflict.Code)
		}
		if expOursOID != "" && liveDiff.Conflict.Ours.BlobOID != expOursOID {
			return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
		}
		if expTheirsOID != "" && liveDiff.Conflict.Theirs.BlobOID != expTheirsOID {
			return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
		}
		return done, branchSvc.ResolveConflict(ctx, target, filePath, resolution)
	})
	return nil
}

func (m *app) conflictSideActionLabel(side model.ConflictResolution, code string, c *model.ConflictDiff) string {
	oursAbsent, theirsAbsent, known := tuiConflictAbsence(code, c)
	if side == model.ConflictOurs {
		if !known {
			return "[m] Use Ours…"
		}
		if oursAbsent {
			return "[m] Delete file…"
		}
		if theirsAbsent {
			return "[m] Keep modified…"
		}
		return "[m] Use Ours…"
	}
	if !known {
		return "[t] Use Theirs…"
	}
	if theirsAbsent {
		return "[t] Delete file…"
	}
	if oursAbsent {
		return "[t] Keep modified…"
	}
	return "[t] Use Theirs…"
}

func (m *app) buildConflictDisplayLines(file model.FileChange, w int) (lines []string, regionLineOffsets []int) {
	s := &m.stage
	c := s.patch.Conflict
	code := tuiConflictCode(file, c)
	oursAbsent, theirsAbsent, _ := tuiConflictAbsence(code, c)
	oursLabel, theirsLabel := m.conflictSideLabels(c)
	isBinary := file.IsBinary || s.patch.IsBinary || (c != nil && (c.Ours.IsBinary || c.Theirs.IsBinary))

	// Neutral status strip (no red wash).
	desc := tuiConflictDescription(code, isBinary)
	markerPart := lipgloss.NewStyle().Foreground(tuiModified).Render("▲ Markers unverified")
	if c != nil {
		switch {
		case c.WorkingMarkers == 0:
			markerPart = lipgloss.NewStyle().Foreground(tuiHealthOK).Bold(true).Render("✓ No markers")
		case c.WorkingMarkers > 0:
			markerPart = lipgloss.NewStyle().Foreground(tuiModified).Bold(true).Render(fmt.Sprintf("▲ %d marker block(s)", c.WorkingMarkers))
		}
	}
	regionPart := ""
	if c != nil && len(c.Regions) > 0 {
		cur := clamp(s.conflictRegion, 1, len(c.Regions))
		regionPart = m.styles.Muted.Render(fmt.Sprintf(" · Region %d/%d [{/}]", cur, len(c.Regions)))
	}
	stripLeft := " " + m.styles.RepoName.Render(desc) + regionPart
	lines = append(lines, onSurface(alignStyled(stripLeft, markerPart+" ", w, m.styles.RowSpace), tuiBgSidebar))

	showSummary := s.conflictSummary || !m.canShowConflictTwoWay()
	if showSummary {
		lines = append(lines, m.renderConflictSummaryLines(file, code, c, oursLabel, theirsLabel, oursAbsent, theirsAbsent, isBinary, w)...)
		return lines, nil
	}

	if w >= 90 {
		body, offsets := m.renderConflictTwoWayLines(file, code, c, oursLabel, theirsLabel, oursAbsent, theirsAbsent, w)
		base := len(lines)
		for _, off := range offsets {
			regionLineOffsets = append(regionLineOffsets, base+off)
		}
		lines = append(lines, body...)
		return lines, regionLineOffsets
	}

	body, offsets := m.renderConflictStackedLines(file, code, c, oursLabel, theirsLabel, oursAbsent, theirsAbsent, w)
	base := len(lines)
	for _, off := range offsets {
		regionLineOffsets = append(regionLineOffsets, base+off)
	}
	lines = append(lines, body...)
	return lines, regionLineOffsets
}

func (m *app) renderConflictSummaryLines(
	file model.FileChange,
	code string,
	c *model.ConflictDiff,
	oursLabel, theirsLabel string,
	oursAbsent, theirsAbsent, isBinary bool,
	w int,
) []string {
	oursStyle := lipgloss.NewStyle().Foreground(tuiSynType).Bold(true)
	theirsStyle := lipgloss.NewStyle().Foreground(tuiSynFunction).Bold(true)
	kv := func(label, val string) string {
		return fit("   "+m.styles.Muted.Render(fit(label, 12))+val, w)
	}
	oursSize, theirsSize := "—", "—"
	oursSHA, theirsSHA := "—", "—"
	if oursAbsent {
		oursSize, oursSHA = "Deleted", "Absent"
	} else if c != nil {
		oursSize = FormatBytes(c.Ours.ByteSize)
		if c.Ours.ShortSHA != "" {
			oursSHA = c.Ours.ShortSHA
		}
	}
	if theirsAbsent {
		theirsSize, theirsSHA = "Deleted", "Absent"
	} else if c != nil {
		theirsSize = FormatBytes(c.Theirs.ByteSize)
		if c.Theirs.ShortSHA != "" {
			theirsSHA = c.Theirs.ShortSHA
		}
	}

	out := []string{
		"",
		fit(" "+oursStyle.Render("● Ours: "+terminalText(oursLabel))+"  "+m.styles.Muted.Render(m.conflictActionHint(model.ConflictOurs, code, c)), w),
		kv("Revision", oursSHA),
		kv("Size", oursSize),
		"",
		fit(" "+theirsStyle.Render("● Theirs: "+terminalText(theirsLabel))+"  "+m.styles.Muted.Render(m.conflictActionHint(model.ConflictTheirs, code, c)), w),
		kv("Revision", theirsSHA),
		kv("Size", theirsSize),
		"",
	}
	if c != nil && c.TooLarge {
		out = append(out, fit(" "+lipgloss.NewStyle().Foreground(tuiModified).Render("◈ File exceeds inline comparison size limit; showing summary."), w))
	}
	if isBinary {
		out = append(out, fit(" "+m.styles.Muted.Render("◈ Binary conflict — choose Ours or Theirs above."), w))
	}
	resolveHint := "[Space] Stage with markers…"
	if c != nil && c.WorkingMarkers == 0 {
		resolveHint = "[Space] Mark Resolved"
	}
	out = append(out, fit(" "+m.styles.Muted.Render("Actions: "+m.conflictActionHint(model.ConflictOurs, code, c)+" · "+m.conflictActionHint(model.ConflictTheirs, code, c)+" · "+resolveHint), w))
	return out
}

func (m *app) conflictActionHint(side model.ConflictResolution, code string, c *model.ConflictDiff) string {
	return m.conflictSideActionLabel(side, code, c)
}

func (m *app) renderConflictTwoWayLines(
	file model.FileChange,
	code string,
	c *model.ConflictDiff,
	oursLabel, theirsLabel string,
	oursAbsent, theirsAbsent bool,
	w int,
) ([]string, []int) {
	bridgeW := 3
	sideW := max(10, (w-bridgeW)/2)
	rightW := max(10, w-bridgeW-sideW)

	oursHdrStyle := lipgloss.NewStyle().Foreground(tuiSynType).Background(tuiBgPane).Bold(true)
	theirsHdrStyle := lipgloss.NewStyle().Foreground(tuiSynFunction).Background(tuiBgPane).Bold(true)
	bridgeHdr := lipgloss.NewStyle().Foreground(tuiTextMuted).Background(tuiBgPane).Render(" # ")

	oursTitle := "● " + terminalText(oursLabel)
	if c.Ours.ShortSHA != "" {
		oursTitle += " " + c.Ours.ShortSHA
	}
	theirsTitle := "● " + terminalText(theirsLabel)
	if c.Theirs.ShortSHA != "" {
		theirsTitle += " " + c.Theirs.ShortSHA
	}
	oursAct := m.conflictSideActionLabel(model.ConflictOurs, code, c)
	theirsAct := m.conflictSideActionLabel(model.ConflictTheirs, code, c)

	leftHdr := onSurface(alignStyled(oursHdrStyle.Render(" "+oursTitle), m.styles.Muted.Render(oursAct+" "), sideW, m.styles.RowSpace), tuiBgPane)
	rightHdr := onSurface(alignStyled(theirsHdrStyle.Render(" "+theirsTitle), m.styles.Muted.Render(theirsAct+" "), rightW, m.styles.RowSpace), tuiBgPane)
	out := []string{leftHdr + bridgeHdr + rightHdr}

	var offsets []int
	seenRegion := 0
	for _, row := range c.Rows {
		isConflict := row.Kind == "conflict"
		if isConflict && row.RegionIndex > seenRegion {
			seenRegion = row.RegionIndex
			offsets = append(offsets, len(out))
		}
		var leftCell, rightCell string
		if oursAbsent {
			leftCell = lipgloss.NewStyle().Foreground(tuiRemoved).Render(fit("  [Deleted on "+terminalText(oursLabel)+"]", sideW))
		} else {
			leftCell = m.renderConflictCell(row.Ours, sideW, isConflict, true)
		}
		if theirsAbsent {
			rightCell = lipgloss.NewStyle().Foreground(tuiRemoved).Render(fit("  [Deleted on "+terminalText(theirsLabel)+"]", rightW))
		} else {
			rightCell = m.renderConflictCell(row.Theirs, rightW, isConflict, false)
		}
		bridgeGlyph := " │ "
		bridgeStyle := lipgloss.NewStyle().Foreground(tuiBorderSubtle)
		if isConflict {
			bridgeStyle = lipgloss.NewStyle().Foreground(tuiModified).Bold(true)
			if row.RegionIndex > 0 && (len(offsets) > 0 && offsets[len(offsets)-1] == len(out)) {
				bridgeGlyph = fmt.Sprintf(" %d ", row.RegionIndex%10)
			}
		}
		out = append(out, leftCell+bridgeStyle.Render(bridgeGlyph)+rightCell)
	}
	if c.Ours.NoTrailingNewline != c.Theirs.NoTrailingNewline {
		lNote, rNote := "", ""
		if c.Ours.NoTrailingNewline {
			lNote = " ∅ no trailing newline"
		}
		if c.Theirs.NoTrailingNewline {
			rNote = " ∅ no trailing newline"
		}
		out = append(out,
			lipgloss.NewStyle().Foreground(tuiModified).Render(fit(lNote, sideW))+
				lipgloss.NewStyle().Foreground(tuiModified).Render(" │ ")+
				lipgloss.NewStyle().Foreground(tuiModified).Render(fit(rNote, rightW)))
	}
	return out, offsets
}

func (m *app) renderConflictStackedLines(
	file model.FileChange,
	code string,
	c *model.ConflictDiff,
	oursLabel, theirsLabel string,
	oursAbsent, theirsAbsent bool,
	w int,
) ([]string, []int) {
	oursHdr := lipgloss.NewStyle().Foreground(tuiSynType).Bold(true)
	theirsHdr := lipgloss.NewStyle().Foreground(tuiSynFunction).Bold(true)
	var out []string
	var offsets []int

	if oursAbsent || theirsAbsent {
		offsets = append(offsets, 0)
		out = append(out, fit(oursHdr.Render("── Ours ("+terminalText(oursLabel)+") ── "+m.conflictSideActionLabel(model.ConflictOurs, code, c)), w))
		if oursAbsent {
			out = append(out, lipgloss.NewStyle().Foreground(tuiRemoved).Render(fit("  Deleted on "+terminalText(oursLabel), w)))
		} else {
			for _, row := range c.Rows {
				if row.Ours != nil && !row.Ours.Spacer {
					out = append(out, m.renderConflictCell(row.Ours, w, true, true))
				}
			}
		}
		out = append(out, fit(theirsHdr.Render("── Theirs ("+terminalText(theirsLabel)+") ── "+m.conflictSideActionLabel(model.ConflictTheirs, code, c)), w))
		if theirsAbsent {
			out = append(out, lipgloss.NewStyle().Foreground(tuiRemoved).Render(fit("  Deleted on "+terminalText(theirsLabel), w)))
		} else {
			for _, row := range c.Rows {
				if row.Theirs != nil && !row.Theirs.Spacer {
					out = append(out, m.renderConflictCell(row.Theirs, w, true, false))
				}
			}
		}
		return out, offsets
	}

	for i := 0; i < len(c.Rows); {
		if c.Rows[i].Kind != "conflict" {
			out = append(out, m.renderConflictCell(c.Rows[i].Ours, w, false, true))
			i++
			continue
		}
		reg := c.Rows[i].RegionIndex
		start := i
		for i < len(c.Rows) && c.Rows[i].Kind == "conflict" && c.Rows[i].RegionIndex == reg {
			i++
		}
		offsets = append(offsets, len(out))
		out = append(out, fit(oursHdr.Render(fmt.Sprintf("── Region %d · Ours (%s) ──", reg, terminalText(oursLabel))), w))
		for _, r := range c.Rows[start:i] {
			if r.Ours != nil && !r.Ours.Spacer {
				out = append(out, m.renderConflictCell(r.Ours, w, true, true))
			}
		}
		out = append(out, fit(theirsHdr.Render(fmt.Sprintf("── Region %d · Theirs (%s) ──", reg, terminalText(theirsLabel))), w))
		for _, r := range c.Rows[start:i] {
			if r.Theirs != nil && !r.Theirs.Spacer {
				out = append(out, m.renderConflictCell(r.Theirs, w, true, false))
			}
		}
	}
	return out, offsets
}

func (m *app) renderConflictCell(cell *model.ConflictCell, w int, isConflict, isOurs bool) string {
	if w <= 0 {
		return ""
	}
	if cell == nil || cell.Spacer {
		return lipgloss.NewStyle().Foreground(tuiBorderSubtle).Render(fit("     ░", w))
	}
	numStr := "    "
	if cell.LineNum > 0 {
		numStr = fmt.Sprintf("%4d", cell.LineNum)
	}
	gutter := lipgloss.NewStyle().Foreground(tuiTextMuted).Render(numStr + " ")
	codeW := max(0, w-5)
	text := terminalText(cell.Text)
	if m.stage.horizontal > 0 {
		text = sliceColumns(text, m.stage.horizontal, codeW)
	}
	code := fit(text, codeW)
	if isConflict {
		bg := tuiAccentSubtle
		if !isOurs {
			bg = tuiRenamedBg
		}
		return gutter + lipgloss.NewStyle().Foreground(tuiTextPrimary).Background(bg).Render(code)
	}
	return gutter + lipgloss.NewStyle().Foreground(tuiTextSecondary).Render(code)
}

func sliceColumns(s string, startCol, maxCols int) string {
	if startCol <= 0 {
		return s
	}
	runes := []rune(s)
	if startCol >= len(runes) {
		return ""
	}
	out := runes[startCol:]
	if maxCols > 0 && len(out) > maxCols {
		out = out[:maxCols]
	}
	return string(out)
}

func (m *app) conflictLines(file model.FileChange, w, h int) []string {
	if h <= 0 || w <= 0 {
		return nil
	}
	all, _ := m.buildConflictDisplayLines(file, w)
	if len(all) == 0 {
		return []string{m.styles.Muted.Render(" No conflict details available.")}
	}
	// Pin status strip (line 0) and scroll body lines below it.
	out := []string{all[0]}
	body := all[1:]
	bodyH := h - 1
	if bodyH <= 0 {
		return out
	}
	start := clamp(m.stage.offset, 0, max(0, len(body)-bodyH))
	for i := start; i < min(len(body), start+bodyH); i++ {
		out = append(out, body[i])
	}
	return out
}

func (m *app) conflictKey(file model.FileChange, k string) tea.Cmd {
	s := &m.stage
	c := s.patch.Conflict
	switch k {
	case "v":
		if m.canShowConflictTwoWay() {
			s.conflictSummary = !s.conflictSummary
			s.offset = 0
			m.rebuildDiffMatches(false)
		}
		return nil
	case "m":
		return m.promptResolveConflict(file, model.ConflictOurs)
	case "t":
		return m.promptResolveConflict(file, model.ConflictTheirs)
	case " ":
		return m.promptResolveConflict(file, model.ConflictMarkResolved)
	case "n", "N":
		if len(s.diffMatches) > 0 {
			step := 1
			if k == "N" {
				step = len(s.diffMatches) - 1
			}
			s.diffMatch = (s.diffMatch + step) % len(s.diffMatches)
			s.offset = s.diffMatches[s.diffMatch]
			return nil
		}
		if s.diffQuery != "" {
			return nil
		}
		fallthrough
	case "{", "}":
		if c != nil && len(c.Regions) > 0 {
			cur := clamp(s.conflictRegion, 1, len(c.Regions))
			if k == "{" || k == "N" {
				cur--
				if cur < 1 {
					cur = len(c.Regions)
				}
			} else {
				cur++
				if cur > len(c.Regions) {
					cur = 1
				}
			}
			s.conflictRegion = cur
			rect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			_, offsets := m.buildConflictDisplayLines(file, max(1, rect.w))
			if cur-1 < len(offsets) && offsets[cur-1] > 0 {
				s.offset = max(0, offsets[cur-1]-1)
			}
		}
		return nil
	case "left":
		s.horizontal = max(0, s.horizontal-8)
		return nil
	case "right":
		s.horizontal += 8
		return nil
	case "^":
		s.horizontal = 0
		return nil
	}
	rect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
	all, _ := m.buildConflictDisplayLines(file, max(1, rect.w))
	bodyCount := max(0, len(all)-1)
	if index, ok := listMove(k, s.offset, bodyCount, max(4, m.height/4)); ok {
		s.offset = index
	}
	return nil
}
