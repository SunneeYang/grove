package diff

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"grove/internal/config"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

const (
	conflictMyersMaxEdits     = 1500
	conflictMinMarkerLen      = 7
	conflictHardMaxSideBytes  = 4 << 20 // Hard per-side cap even when Force=true.
	conflictHardMaxSideLines  = 50_000
	conflictHighlightMaxBytes = 256 << 10 // Skip syntax highlighting above 256 KiB combined.
	conflictHighlightMaxLines = 4_000     // Skip syntax highlighting above 4,000 combined lines.
	conflictMaxTotalTokens    = 25_000    // Drop cell tokens when total exceeds budget.
	conflictMaxWordDiffPairs  = 1_000     // Avoid spending CPU on thousands of word-LCS pairs.
	conflictMaxJSONBytes      = 4 << 20   // Target ceiling well under the 32 MiB RPC frame cap.
)

type conflictStageInfo struct {
	oid  string
	mode string
}

func (s *Service) readUnmergedStages(ctx context.Context, repoPath, filePath string) (map[int]conflictStageInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "--literal-pathspecs", "ls-files", "--unmerged", "--full-name", "-z", "--", filePath)
	if err != nil {
		return nil, err
	}
	return parseUnmergedStageOIDs(raw, filePath), nil
}

func (s *Service) buildConflictDiffWithStages(ctx context.Context, repoPath string, change model.FileChange, opts DiffOptions, stages map[int]conflictStageInfo) (*model.ConflictDiff, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(stages) == 0 {
		return nil, nil
	}

	code := change.ConflictCode
	if code == "" {
		_, has1 := stages[1]
		_, has2 := stages[2]
		_, has3 := stages[3]
		code = conflictCodeFromStages(has1, has2, has3)
	}

	maxBytes := s.limits.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = config.Default().Diff.MaxFileBytes
	}
	maxLines := s.limits.MaxFileLines
	if maxLines <= 0 {
		maxLines = config.Default().Diff.MaxFileLines
	}

	out := &model.ConflictDiff{
		Code:           code,
		Ours:           model.ConflictSide{Label: "Ours"},
		Theirs:         model.ConflictSide{Label: "Theirs"},
		WorkingMarkers: scanWorkingMarkers(repoPath, change.Path, maxBytes),
	}

	oursStage, hasOurs := stages[2]
	theirsStage, hasTheirs := stages[3]
	if !hasOurs {
		out.Ours.Absent = true
	} else {
		out.Ours.BlobOID = oursStage.oid
		out.Ours.ShortSHA = shortConflictOID(oursStage.oid)
	}
	if !hasTheirs {
		out.Theirs.Absent = true
	} else {
		out.Theirs.BlobOID = theirsStage.oid
		out.Theirs.ShortSHA = shortConflictOID(theirsStage.oid)
	}

	if out.Ours.Absent && out.Theirs.Absent {
		out.SummaryOnly = true
		return out, nil
	}

	// Resolve blob metadata for present sides via pooled cat-file --batch-check.
	var checkOIDs []string
	if hasOurs && oursStage.oid != "" {
		checkOIDs = append(checkOIDs, oursStage.oid)
	}
	if hasTheirs && theirsStage.oid != "" && theirsStage.oid != oursStage.oid {
		checkOIDs = append(checkOIDs, theirsStage.oid)
	}

	type sideBlob struct {
		size   int64
		isBlob bool
		data   []byte
	}
	metaByOID := make(map[string]sideBlob, len(checkOIDs))
	if len(checkOIDs) > 0 {
		metas, err := s.runner.CatFileBatchCheck(ctx, repoPath, checkOIDs)
		if err != nil {
			return nil, err
		}
		for i, oid := range checkOIDs {
			if i >= len(metas) || metas[i].Missing {
				continue
			}
			metaByOID[oid] = sideBlob{
				size:   metas[i].Size,
				isBlob: metas[i].Type == "blob",
			}
		}
	}

	oursMeta := metaByOID[oursStage.oid]
	theirsMeta := metaByOID[theirsStage.oid]
	if hasOurs {
		out.Ours.ByteSize = oursMeta.size
		if !oursMeta.isBlob {
			out.Ours.IsBinary = true
		}
	}
	if hasTheirs {
		out.Theirs.ByteSize = theirsMeta.size
		if !theirsMeta.isBlob {
			out.Theirs.IsBinary = true
		}
	}

	sideByteLimit := maxBytes
	if opts.Force {
		sideByteLimit = max(maxBytes, conflictHardMaxSideBytes)
	}
	if sideByteLimit > conflictHardMaxSideBytes {
		sideByteLimit = conflictHardMaxSideBytes
	}
	if out.Ours.ByteSize > sideByteLimit || out.Theirs.ByteSize > sideByteLimit {
		out.TooLarge = true
		out.SummaryOnly = true
		return out, nil
	}

	// Fetch present blob payloads via pooled cat-file --batch.
	var fetchOIDs []string
	for _, oid := range checkOIDs {
		m, ok := metaByOID[oid]
		if !ok || !m.isBlob {
			continue
		}
		fetchOIDs = append(fetchOIDs, oid)
	}
	if len(fetchOIDs) > 0 {
		payloads, err := s.runner.CatFileBatch(ctx, repoPath, fetchOIDs, max(sideByteLimit, 1))
		if err != nil {
			return nil, err
		}
		for i, oid := range fetchOIDs {
			if i < len(payloads) {
				b := metaByOID[oid]
				b.data = payloads[i]
				metaByOID[oid] = b
			}
		}
	}

	var oursData, theirsData []byte
	if hasOurs {
		oursData = metaByOID[oursStage.oid].data
		if !out.Ours.IsBinary && bytes.IndexByte(oursData, 0) >= 0 {
			out.Ours.IsBinary = true
		}
	}
	if hasTheirs {
		theirsData = metaByOID[theirsStage.oid].data
		if !out.Theirs.IsBinary && bytes.IndexByte(theirsData, 0) >= 0 {
			out.Theirs.IsBinary = true
		}
	}

	if out.Ours.IsBinary || out.Theirs.IsBinary {
		out.SummaryOnly = true
		return out, nil
	}

	if hasOurs {
		out.Ours.NoTrailingNewline = len(oursData) > 0 && oursData[len(oursData)-1] != '\n'
	}
	if hasTheirs {
		out.Theirs.NoTrailingNewline = len(theirsData) > 0 && theirsData[len(theirsData)-1] != '\n'
	}

	oursText := string(oursData)
	theirsText := string(theirsData)
	oursLines := sourceLinesText(oursText)
	theirsLines := sourceLinesText(theirsText)

	sideLineLimit := maxLines
	if opts.Force {
		sideLineLimit = max(maxLines, conflictHardMaxSideLines)
	}
	if sideLineLimit > conflictHardMaxSideLines {
		sideLineLimit = conflictHardMaxSideLines
	}
	if len(oursLines) > sideLineLimit || len(theirsLines) > sideLineLimit {
		out.TooLarge = true
		out.SummaryOnly = true
		return out, nil
	}

	var oursTokens, theirsTokens [][]model.HighlightToken
	combinedBytes := int64(len(oursData)) + int64(len(theirsData))
	combinedLines := len(oursLines) + len(theirsLines)
	if opts.Highlight && s.hl != nil && combinedBytes <= conflictHighlightMaxBytes && combinedLines <= conflictHighlightMaxLines {
		hlOpts := highlight.DocumentAnalysisOptions{NeedHighlight: true}
		oursSrc := loadedSource{data: oursData, size: out.Ours.ByteSize, oid: out.Ours.BlobOID}
		theirsSrc := loadedSource{data: theirsData, size: out.Theirs.ByteSize, oid: out.Theirs.BlobOID}
		switch {
		case len(oursData) > 0 && len(theirsData) > 0:
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				oursTokens = s.analyzeSideCached(ctx, repoPath, change.Path, oursSrc, oursText, hlOpts).Tokens
			}()
			theirsTokens = s.analyzeSideCached(ctx, repoPath, change.Path, theirsSrc, theirsText, hlOpts).Tokens
			wg.Wait()
		case len(oursData) > 0:
			oursTokens = s.analyzeSideCached(ctx, repoPath, change.Path, oursSrc, oursText, hlOpts).Tokens
		case len(theirsData) > 0:
			theirsTokens = s.analyzeSideCached(ctx, repoPath, change.Path, theirsSrc, theirsText, hlOpts).Tokens
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	if out.Ours.Absent || out.Theirs.Absent {
		out.Rows, out.Regions = buildOneSidedConflictRows(oursLines, theirsLines, oursTokens, theirsTokens, out.Ours.Absent)
		enforceConflictResponseBudget(out)
		return out, nil
	}

	rows, regions, err := alignTwoWayConflict(ctx, oursLines, theirsLines, oursTokens, theirsTokens)
	if err != nil {
		return nil, err
	}
	if out.Ours.NoTrailingNewline != out.Theirs.NoTrailingNewline && len(rows) > 0 {
		last := len(rows) - 1
		if rows[last].Kind == "context" {
			regionIdx := len(regions) + 1
			rows[last].Kind = "conflict"
			rows[last].RegionIndex = regionIdx
			regions = append(regions, model.ConflictRegion{
				Index:       regionIdx,
				StartRow:    last,
				EndRow:      last,
				OursLines:   1,
				TheirsLines: 1,
			})
		}
	}
	out.Rows = rows
	out.Regions = regions
	enforceConflictResponseBudget(out)
	return out, nil
}

// enforceConflictResponseBudget keeps serialized ConflictDiff payloads well under
// the RPC frame limit by degrading gracefully: drop Tokens -> drop WordSpans -> SummaryOnly.
func enforceConflictResponseBudget(c *model.ConflictDiff) {
	if c == nil || len(c.Rows) == 0 {
		return
	}
	estBytes, totalTokens := estimateConflictJSONBytes(c)
	if totalTokens > conflictMaxTotalTokens || estBytes > conflictMaxJSONBytes {
		for i := range c.Rows {
			if c.Rows[i].Ours != nil {
				c.Rows[i].Ours.Tokens = nil
			}
			if c.Rows[i].Theirs != nil {
				c.Rows[i].Theirs.Tokens = nil
			}
		}
		estBytes, _ = estimateConflictJSONBytes(c)
	}
	if estBytes > conflictMaxJSONBytes {
		for i := range c.Rows {
			if c.Rows[i].Ours != nil {
				c.Rows[i].Ours.WordSpans = nil
			}
			if c.Rows[i].Theirs != nil {
				c.Rows[i].Theirs.WordSpans = nil
			}
		}
		estBytes, _ = estimateConflictJSONBytes(c)
	}
	if estBytes > conflictMaxJSONBytes {
		c.Rows = nil
		c.Regions = nil
		c.TooLarge = true
		c.SummaryOnly = true
	}
}

func estimateConflictJSONBytes(c *model.ConflictDiff) (bytesEst int64, totalTokens int) {
	bytesEst = 512 + int64(len(c.Regions)*72)
	for i := range c.Rows {
		bytesEst += 120
		for _, cell := range [2]*model.ConflictCell{c.Rows[i].Ours, c.Rows[i].Theirs} {
			if cell == nil {
				continue
			}
			bytesEst += 80 + jsonEscapedLen(cell.Text)
			totalTokens += len(cell.Tokens)
			for j := range cell.Tokens {
				bytesEst += 64 + jsonEscapedLen(cell.Tokens[j].Text) + int64(len(cell.Tokens[j].Type)+len(cell.Tokens[j].ColorHex))
			}
			bytesEst += int64(len(cell.WordSpans) * 28)
		}
	}
	return bytesEst, totalTokens
}

func jsonEscapedLen(s string) int64 {
	n := int64(len(s))
	for i := range len(s) {
		switch s[i] {
		case '<', '>', '&':
			n += 5
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			n++
		default:
			if s[i] < 0x20 {
				n += 5
			}
		}
	}
	return n
}

func parseUnmergedStageOIDs(raw []byte, targetPath string) map[int]conflictStageInfo {
	stages := make(map[int]conflictStageInfo, 3)
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, 0)
		var record []byte
		if end < 0 {
			record, raw = raw, nil
		} else {
			record, raw = raw[:end], raw[end+1:]
		}
		meta, pathBytes, ok := bytes.Cut(record, []byte{'\t'})
		if !ok || string(pathBytes) != targetPath {
			continue
		}
		fields := bytes.Fields(meta)
		if len(fields) < 3 {
			continue
		}
		stage, err := strconv.Atoi(string(fields[2]))
		if err != nil || stage < 1 || stage > 3 {
			continue
		}
		stages[stage] = conflictStageInfo{
			mode: string(fields[0]),
			oid:  string(fields[1]),
		}
	}
	return stages
}

func conflictCodeHasStage(code string, stage int) bool {
	switch code {
	case "UU":
		return stage == 1 || stage == 2 || stage == 3
	case "AA":
		return stage == 2 || stage == 3
	case "DU":
		return stage == 1 || stage == 3
	case "UD":
		return stage == 1 || stage == 2
	case "DD":
		return stage == 1
	case "AU":
		return stage == 2
	case "UA":
		return stage == 3
	default:
		return true
	}
}

func conflictCodeFromStages(has1, has2, has3 bool) string {
	switch {
	case has1 && has2 && has3:
		return "UU"
	case !has1 && has2 && has3:
		return "AA"
	case has1 && !has2 && has3:
		return "DU"
	case has1 && has2 && !has3:
		return "UD"
	case has1 && !has2 && !has3:
		return "DD"
	case !has1 && has2 && !has3:
		return "AU"
	case !has1 && !has2 && has3:
		return "UA"
	default:
		return ""
	}
}

func shortConflictOID(oid string) string {
	if len(oid) > 7 {
		return oid[:7]
	}
	return oid
}

// scanWorkingMarkers counts complete Git conflict marker blocks in the working-tree
// file without following symlinks in any path component. Returns -1 if missing,
// symlinked, non-regular, changed during open, binary, too large, or markers are corrupt.
func scanWorkingMarkers(repoPath, relPath string, maxBytes int64) int {
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return -1
	}
	defer root.Close()

	parts := strings.Split(relPath, "/")
	var sub string
	var info os.FileInfo
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return -1
		}
		if i == 0 {
			sub = part
		} else {
			sub = filepath.Join(sub, part)
		}
		segInfo, statErr := root.Lstat(sub)
		if statErr != nil || segInfo.Mode()&os.ModeSymlink != 0 {
			return -1
		}
		if i < len(parts)-1 {
			if !segInfo.IsDir() {
				return -1
			}
			continue
		}
		if !segInfo.Mode().IsRegular() || segInfo.Size() > maxBytes {
			return -1
		}
		info = segInfo
	}
	if info == nil {
		return -1
	}

	file, err := root.Open(sub)
	if err != nil {
		return -1
	}
	st, statErr := file.Stat()
	if statErr != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) || st.Size() > maxBytes {
		file.Close()
		return -1
	}
	data, _, err := readLimitedPrealloc(file, st.Size(), maxBytes)
	file.Close()
	if err != nil || data == nil || bytes.IndexByte(data, 0) >= 0 {
		return -1
	}
	return countConflictMarkerBlocks(data)
}

// countConflictMarkerBlocks returns the number of complete conflict marker blocks,
// 0 if clean, or -1 if unclosed, orphaned, or mismatched conflict markers are detected.
// Standalone ======= lines outside an open block (e.g. Markdown headings) are ignored.
func countConflictMarkerBlocks(data []byte) int {
	const (
		stateNone = iota
		stateOurs
		stateBase
		stateTheirs
	)
	state := stateNone
	markerLen := 0
	count := 0
	for len(data) > 0 {
		var line []byte
		if nl := bytes.IndexByte(data, '\n'); nl >= 0 {
			line, data = data[:nl], data[nl+1:]
		} else {
			line, data = data, nil
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})

		startN := matchConflictMarker(line, '<', true)
		baseN := matchConflictMarker(line, '|', true)
		sepN := matchConflictMarker(line, '=', false)
		endN := matchConflictMarker(line, '>', true)

		switch state {
		case stateNone:
			switch {
			case startN > 0:
				state = stateOurs
				markerLen = startN
			case baseN > 0 || endN > 0:
				return -1
			}
		case stateOurs:
			switch {
			case baseN > 0:
				if baseN != markerLen {
					return -1
				}
				state = stateBase
			case sepN > 0:
				if sepN != markerLen {
					return -1
				}
				state = stateTheirs
			case startN > 0 || endN > 0:
				return -1
			}
		case stateBase:
			switch {
			case sepN > 0:
				if sepN != markerLen {
					return -1
				}
				state = stateTheirs
			case startN > 0 || baseN > 0 || endN > 0:
				return -1
			}
		case stateTheirs:
			switch {
			case endN > 0:
				if endN != markerLen {
					return -1
				}
				count++
				state = stateNone
				markerLen = 0
			case startN > 0 || baseN > 0 || sepN > 0:
				return -1
			}
		}
	}
	if state != stateNone {
		return -1
	}
	return count
}

func matchConflictMarker(line []byte, ch byte, allowLabel bool) int {
	n := 0
	for n < len(line) && line[n] == ch {
		n++
	}
	if n < conflictMinMarkerLen {
		return 0
	}
	if n == len(line) || (allowLabel && line[n] == ' ') {
		return n
	}
	return 0
}

func buildOneSidedConflictRows(oursLines, theirsLines []string, oursTokens, theirsTokens [][]model.HighlightToken, oursAbsent bool) ([]model.ConflictAlignedRow, []model.ConflictRegion) {
	n := max(len(oursLines), len(theirsLines))
	if n == 0 {
		return nil, nil
	}
	rows := make([]model.ConflictAlignedRow, n)
	for i := range n {
		var oursCell, theirsCell *model.ConflictCell
		if oursAbsent {
			oursCell = &model.ConflictCell{Spacer: true}
			theirsCell = &model.ConflictCell{
				LineNum: i + 1,
				Text:    theirsLines[i],
				Tokens:  tokenRowAt(theirsTokens, i),
			}
		} else {
			oursCell = &model.ConflictCell{
				LineNum: i + 1,
				Text:    oursLines[i],
				Tokens:  tokenRowAt(oursTokens, i),
			}
			theirsCell = &model.ConflictCell{Spacer: true}
		}
		rows[i] = model.ConflictAlignedRow{
			Kind:        "conflict",
			RegionIndex: 1,
			Ours:        oursCell,
			Theirs:      theirsCell,
		}
	}
	regions := []model.ConflictRegion{{
		Index:       1,
		StartRow:    0,
		EndRow:      n - 1,
		OursLines:   len(oursLines),
		TheirsLines: len(theirsLines),
	}}
	return rows, regions
}

func tokenRowAt(tokens [][]model.HighlightToken, idx int) []model.HighlightToken {
	if idx < 0 || idx >= len(tokens) {
		return nil
	}
	return tokens[idx]
}

type lineEditOp uint8

const (
	lineOpEqual lineEditOp = iota
	lineOpDelete
	lineOpInsert
)

func alignTwoWayConflict(ctx context.Context, oursLines, theirsLines []string, oursTokens, theirsTokens [][]model.HighlightToken) ([]model.ConflictAlignedRow, []model.ConflictRegion, error) {
	prefix := 0
	for prefix < len(oursLines) && prefix < len(theirsLines) && oursLines[prefix] == theirsLines[prefix] {
		prefix++
	}
	suffix := 0
	for prefix+suffix < len(oursLines) && prefix+suffix < len(theirsLines) &&
		oursLines[len(oursLines)-1-suffix] == theirsLines[len(theirsLines)-1-suffix] {
		suffix++
	}

	aMid := oursLines[prefix : len(oursLines)-suffix]
	bMid := theirsLines[prefix : len(theirsLines)-suffix]
	ops, err := myersDiffLines(ctx, aMid, bMid)
	if err != nil {
		return nil, nil, err
	}

	rows := make([]model.ConflictAlignedRow, 0, max(len(oursLines), len(theirsLines)))
	var regions []model.ConflictRegion
	var scratch []uint16
	wordDiffPairs := 0

	appendContext := func(oi, ti int) {
		rows = append(rows, model.ConflictAlignedRow{
			Kind:        "context",
			RegionIndex: 0,
			Ours: &model.ConflictCell{
				LineNum: oi + 1,
				Text:    oursLines[oi],
				Tokens:  tokenRowAt(oursTokens, oi),
			},
			Theirs: &model.ConflictCell{
				LineNum: ti + 1,
				Text:    theirsLines[ti],
				Tokens:  tokenRowAt(theirsTokens, ti),
			},
		})
	}

	for i := range prefix {
		appendContext(i, i)
	}

	oi, ti := prefix, prefix
	for idx := 0; idx < len(ops); {
		if ops[idx] == lineOpEqual {
			appendContext(oi, ti)
			oi++
			ti++
			idx++
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		oursStart, theirsStart := oi, ti
		oursCount, theirsCount := 0, 0
		for idx < len(ops) && ops[idx] != lineOpEqual {
			if ops[idx] == lineOpDelete {
				oursCount++
				oi++
			} else {
				theirsCount++
				ti++
			}
			idx++
		}

		regionIdx := len(regions) + 1
		startRow := len(rows)
		span := max(oursCount, theirsCount)
		for k := range span {
			var oursCell, theirsCell *model.ConflictCell
			if k < oursCount {
				lineIdx := oursStart + k
				oursCell = &model.ConflictCell{
					LineNum: lineIdx + 1,
					Text:    oursLines[lineIdx],
					Tokens:  tokenRowAt(oursTokens, lineIdx),
				}
			} else {
				oursCell = &model.ConflictCell{Spacer: true}
			}
			if k < theirsCount {
				lineIdx := theirsStart + k
				theirsCell = &model.ConflictCell{
					LineNum: lineIdx + 1,
					Text:    theirsLines[lineIdx],
					Tokens:  tokenRowAt(theirsTokens, lineIdx),
				}
			} else {
				theirsCell = &model.ConflictCell{Spacer: true}
			}
			if !oursCell.Spacer && !theirsCell.Spacer && wordDiffPairs < conflictMaxWordDiffPairs {
				wordDiffPairs++
				if aSegs, bSegs, ok := diffWordSegments(ctx, oursCell.Text, theirsCell.Text, &scratch); ok {
					oursCell.WordSpans = wordSpansFromSegments(aSegs)
					theirsCell.WordSpans = wordSpansFromSegments(bSegs)
				}
			}
			rows = append(rows, model.ConflictAlignedRow{
				Kind:        "conflict",
				RegionIndex: regionIdx,
				Ours:        oursCell,
				Theirs:      theirsCell,
			})
		}
		regions = append(regions, model.ConflictRegion{
			Index:       regionIdx,
			StartRow:    startRow,
			EndRow:      len(rows) - 1,
			OursLines:   oursCount,
			TheirsLines: theirsCount,
		})
	}

	for s := range suffix {
		appendContext(len(oursLines)-suffix+s, len(theirsLines)-suffix+s)
	}
	return rows, regions, nil
}

func wordSpansFromSegments(segments []wordSegment) []model.WordSpan {
	var spans []model.WordSpan
	for _, seg := range segments {
		if seg.matched || seg.start >= seg.end {
			continue
		}
		if n := len(spans); n > 0 && spans[n-1].End == seg.start {
			spans[n-1].End = seg.end
		} else {
			spans = append(spans, model.WordSpan{Start: seg.start, End: seg.end})
		}
	}
	return spans
}

// myersDiffLines computes a shortest edit script between a and b, falling back
// to a single replace block when edit distance exceeds conflictMyersMaxEdits.
func myersDiffLines(ctx context.Context, a, b []string) ([]lineEditOp, error) {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil, nil
	}
	if n == 0 {
		ops := make([]lineEditOp, m)
		for i := range ops {
			ops[i] = lineOpInsert
		}
		return ops, nil
	}
	if m == 0 {
		ops := make([]lineEditOp, n)
		for i := range ops {
			ops[i] = lineOpDelete
		}
		return ops, nil
	}

	maxD := min(n+m, conflictMyersMaxEdits)
	offset := maxD
	v := make([]int32, 2*maxD+1)
	trace := make([][]int32, 0, min(maxD+1, 64))
	foundD := -1

	for d := 0; d <= maxD; d++ {
		if d&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for k := -d; k <= d; k += 2 {
			var x int32
			if d == 0 {
				x = 0
			} else if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - int32(k)
			for int(x) < n && int(y) < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if int(x) >= n && int(y) >= m {
				foundD = d
				break
			}
		}
		if foundD >= 0 {
			break
		}
		snap := make([]int32, 2*d+1)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)
	}

	if foundD < 0 {
		// shortcut: fall back to one combined conflict block when edit distance exceeds conflictMyersMaxEdits; upgrade to linear-space Myers if huge divergent conflict alignment is needed.
		ops := make([]lineEditOp, 0, n+m)
		for range n {
			ops = append(ops, lineOpDelete)
		}
		for range m {
			ops = append(ops, lineOpInsert)
		}
		return ops, nil
	}

	ops := make([]lineEditOp, 0, n+m)
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prev := trace[d-1]
		prevOffset := d - 1
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[prevOffset+k-1] < prev[prevOffset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := int(prev[prevOffset+prevK])
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			ops = append(ops, lineOpEqual)
			x--
			y--
		}
		if prevK == k+1 {
			ops = append(ops, lineOpInsert)
			y = prevY
		} else {
			ops = append(ops, lineOpDelete)
			x = prevX
		}
	}
	for x > 0 && y > 0 {
		ops = append(ops, lineOpEqual)
		x--
		y--
	}

	for l, r := 0, len(ops)-1; l < r; l, r = l+1, r-1 {
		ops[l], ops[r] = ops[r], ops[l]
	}
	return ops, nil
}
