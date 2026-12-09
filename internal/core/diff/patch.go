package diff

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

const noNewline = "\\ No newline at end of file"

func memoSources(fn func() (sourcePair, error)) func() (sourcePair, error) {
	var pair sourcePair
	var err error
	var loaded bool
	return func() (sourcePair, error) {
		if !loaded {
			pair, err = fn()
			loaded = true
		}
		return pair, err
	}
}

func (s *Service) patch(ctx context.Context, repoPath string, command []string, change model.FileChange, opts DiffOptions) (model.FileDiff, error) {
	result := model.FileDiff{Kind: model.DiffKindText, Path: change.Path, OldPath: change.OldPath, Status: change.Status}
	sources := memoSources(func() (sourcePair, error) { return s.patchSources(ctx, repoPath, command, change, opts.Staged) })
	preloaded, hasPreloaded, err := s.loadStructured(ctx, repoPath, &result, opts.TableDiffOptions, sources)
	if err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	contextLines := opts.ContextLines
	if contextLines == 0 {
		contextLines = 3
	}
	if contextLines < 0 {
		return result, fmt.Errorf("diff context lines must be non-negative")
	}

	oldPath := change.Path
	if change.OldPath != "" {
		oldPath = change.OldPath
	}
	paths := []string{change.Path}
	if oldPath != change.Path {
		paths = append(paths, oldPath)
	}
	flags := machineDiff
	if opts.IgnoreWhitespace {
		flags = slices.Concat(flags, []string{"-w"})
	}
	baseArgs := slices.Concat([]string{"-c", "core.quotePath=true", "-c", "diff.suppressBlankEmpty=false"}, command, flags, []string{
		"--patch", "--unified=" + strconv.Itoa(contextLines), "--src-prefix=a/", "--dst-prefix=b/",
		"--output-indicator-new=+", "--output-indicator-old=-", "--output-indicator-context= ",
		"--line-prefix=", "--submodule=short",
	})
	header := "diff --git " + quoteGitPath("a/"+oldPath) + " " + quoteGitPath("b/"+change.Path) + "\n"

	var raw string
	if opts.Force {
		args := slices.Concat(baseArgs, []string{"--"}, paths)
		out, err := s.runner.RunBytes(ctx, repoPath, args...)
		if err != nil {
			return result, err
		}
		raw, err = s.measureBytes(ctx, out, &result, true, header)
		if err != nil || result.IsBinary || result.TooLarge {
			return result, err
		}
	} else {
		memLimit := max(s.limits.MaxFileBytes+64*1024, 1<<20)
		args := slices.Concat(baseArgs, []string{"--"}, paths)
		out, err := s.runner.RunBytesLimited(ctx, repoPath, memLimit, args...)
		if err == nil {
			raw, err = s.measureBytes(ctx, out, &result, false, header)
			if err != nil || result.IsBinary || result.TooLarge {
				return result, err
			}
		} else if ctx.Err() == nil && strings.Contains(err.Error(), "Git output exceeds") {
			// Fall back to a temporary file only for oversized diffs (> memLimit) so Go memory
			// remains bounded while still reporting exact FileBytes and TotalLines.
			file, tmpErr := os.CreateTemp("", "grove-diff-*")
			if tmpErr != nil {
				return result, tmpErr
			}
			defer os.Remove(file.Name())
			defer file.Close()
			tmpArgs := slices.Concat(baseArgs, []string{"--output=" + file.Name(), "--"}, paths)
			if _, runErr := s.runner.Run(ctx, repoPath, tmpArgs...); runErr != nil {
				return result, runErr
			}
			raw, err = s.measure(ctx, file, &result, false, header)
			if err != nil || result.IsBinary || result.TooLarge {
				return result, err
			}
		} else {
			return result, err
		}
	}
	return s.finishPatch(ctx, repoPath, result, raw, opts, sources, preloaded, hasPreloaded)
}

func (s *Service) measureBytes(ctx context.Context, data []byte, result *model.FileDiff, force bool, header string) (string, error) {
	headerBytes := []byte(header)
	var raw strings.Builder
	selected := header == ""
	selStart, selEnd := -1, -1
	multi := false
	pos := 0
	lineNum := 0
	for pos < len(data) {
		if lineNum&255 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		lineNum++
		rest := data[pos:]
		var line []byte
		if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl+1]
		} else {
			line = rest
		}
		if len(headerBytes) > 0 && bytes.HasPrefix(line, []byte("diff --git ")) {
			selected = bytes.Equal(line, headerBytes)
		}
		if selected && len(line) != 0 {
			result.FileBytes += int64(len(line))
			result.TotalLines++
			if bytes.IndexByte(line, 0) >= 0 ||
				(len(headerBytes) > 0 && (bytes.HasPrefix(line, []byte("Binary files ")) ||
					bytes.Equal(line, []byte("GIT binary patch\n")))) {
				result.IsBinary = true
			}
			if !force && (result.FileBytes > s.limits.MaxFileBytes || result.TotalLines > s.limits.MaxFileLines) {
				result.TooLarge, result.Truncated = true, true
			}
			if result.IsBinary || result.TooLarge {
				raw.Reset()
				selStart, selEnd, multi = -1, -1, false
			} else if !multi {
				if selStart < 0 {
					selStart, selEnd = pos, pos+len(line)
				} else if selEnd == pos {
					selEnd = pos + len(line)
				} else {
					multi = true
					raw.Grow(selEnd - selStart + len(line))
					raw.Write(data[selStart:selEnd])
					raw.Write(line)
				}
			} else {
				raw.Write(line)
			}
		}
		pos += len(line)
	}
	if result.IsBinary || result.TooLarge {
		return "", nil
	}
	if multi {
		return raw.String(), nil
	}
	if selStart >= 0 {
		return string(data[selStart:selEnd]), nil
	}
	return "", nil
}

// measure retains only a loadable diff. ReadSlice handles arbitrarily long
// lines without allocating them in full merely to count bytes and lines.
func (s *Service) measure(ctx context.Context, input io.Reader, result *model.FileDiff, force bool, header string) (string, error) {
	reader := bufio.NewReaderSize(input, 32*1024)
	var raw strings.Builder
	atLineStart, selected := true, header == ""
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		chunk, err := reader.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return "", err
		}
		if atLineStart && header != "" && bytes.HasPrefix(chunk, []byte("diff --git ")) {
			selected = string(chunk) == header
		}
		if selected && len(chunk) != 0 {
			result.FileBytes += int64(len(chunk))
			if atLineStart {
				result.TotalLines++
			}
			if bytes.IndexByte(chunk, 0) >= 0 ||
				(header != "" && atLineStart && (bytes.HasPrefix(chunk, []byte("Binary files ")) ||
					bytes.Equal(chunk, []byte("GIT binary patch\n")))) {
				result.IsBinary = true
			}
			if !force && (result.FileBytes > s.limits.MaxFileBytes || result.TotalLines > s.limits.MaxFileLines) {
				result.TooLarge, result.Truncated = true, true
			}
			if result.IsBinary || result.TooLarge {
				raw.Reset()
			} else {
				if raw.Len() == 0 {
					raw.Grow(4096)
				}
				raw.Write(chunk)
			}
		}
		if err == io.EOF {
			break
		}
		atLineStart = err != bufio.ErrBufferFull
	}
	return raw.String(), nil
}

func (s *Service) untrackedDiff(ctx context.Context, repoPath string, change model.FileChange, opts DiffOptions) (model.FileDiff, error) {
	result := model.FileDiff{Kind: model.DiffKindText, Path: change.Path, Status: change.Status}
	sources := memoSources(func() (sourcePair, error) { return sourcePair{next: fileSource{path: change.Path}}, nil })
	preloaded, hasPreloaded, err := s.loadStructured(ctx, repoPath, &result, opts.TableDiffOptions, sources)
	if err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	var source, mode string
	if hasPreloaded && preloaded.next.err == nil && preloaded.next.data != nil {
		mode = preloaded.next.mode
		source, err = s.measureBytes(ctx, preloaded.next.data, &result, opts.Force, "")
		if err != nil || result.IsBinary || result.TooLarge {
			return result, err
		}
	} else {
		root, err := os.OpenRoot(repoPath)
		if err != nil {
			return result, err
		}
		defer root.Close()
		info, err := root.Lstat(filepath.FromSlash(change.Path))
		if err != nil {
			return result, err
		}
		input, m, err := openWorktreeFileInfo(root, change.Path, info)
		if err != nil {
			return result, err
		}
		defer input.Close()
		mode = m
		source, err = s.measure(ctx, input, &result, opts.Force, "")
		if err != nil || result.IsBinary || result.TooLarge {
			return result, err
		}
		var mtimeNs int64
		if info.Mode().IsRegular() {
			mtimeNs = info.ModTime().UnixNano()
		}
		preloaded = loadedPair{
			next: loadedSource{
				data:    []byte(source),
				size:    result.FileBytes,
				mtimeNs: mtimeNs,
				mode:    mode,
			},
		}
		hasPreloaded = true
	}
	header := fmt.Sprintf("@@ -0,0 +1,%d @@", result.TotalLines)
	var raw strings.Builder
	raw.Grow(len(source) + result.TotalLines + 256)
	old, new := quoteGitPath("a/"+change.Path), quoteGitPath("b/"+change.Path)
	fmt.Fprintf(&raw, "diff --git %s %s\nnew file mode %s\n", old, new, mode)
	if source != "" {
		fmt.Fprintf(&raw, "--- /dev/null\n+++ %s\n%s\n", new, header)
		for line := range strings.SplitAfterSeq(source, "\n") {
			if line == "" {
				continue
			}
			raw.WriteByte('+')
			raw.WriteString(line)
		}
		if !strings.HasSuffix(source, "\n") {
			raw.WriteByte('\n')
			raw.WriteString(noNewline + "\n")
		}
	}
	return s.finishPatch(ctx, repoPath, result, raw.String(), opts, sources, preloaded, hasPreloaded)
}

func (s *Service) analyzeSideCached(ctx context.Context, repoPath, path string, src loadedSource, text string, opts highlight.DocumentAnalysisOptions) ([]string, highlight.DocumentAnalysis) {
	style := s.hl.StyleName()
	key, cacheable := makeDocCacheKey(repoPath, path, style, src, opts)
	if cacheable {
		if cached, ok := s.docCache.get(key); ok {
			analysis := cached.analysis
			analysis.Tokens = slices.Clone(analysis.Tokens)
			return slices.Clone(cached.lines), analysis
		}
	}
	lines := sourceLinesText(text)
	analysis := highlight.AnalyzeDocument(ctx, s.hl, path, src.data, text, opts)
	canStore := cacheable && ctx.Err() == nil &&
		(!opts.NeedHighlight || analysis.Tokens != nil) &&
		(!opts.NeedStructure || analysis.StructureReason != "budget" || len(src.data) > highlight.MaxStructureBytes || len(lines) > 10_000)
	if canStore {
		stored := cachedDoc{lines: lines, analysis: analysis}
		s.docCache.put(key, stored, estimateDocBytes(len(src.data), stored))
		resAnalysis := analysis
		resAnalysis.Tokens = slices.Clone(analysis.Tokens)
		return slices.Clone(lines), resAnalysis
	}
	return lines, analysis
}

func (s *Service) finishPatch(ctx context.Context, repoPath string, result model.FileDiff, raw string, opts DiffOptions, sources func() (sourcePair, error), preloaded loadedPair, hasPreloaded bool) (model.FileDiff, error) {
	hunks, err := parseHunks(raw)
	if err != nil {
		return result, err
	}
	result.Raw, result.Hunks = raw, hunks
	if opts.IgnoreWhitespace && result.Status != "?" {
		for i := range result.Hunks {
			result.Hunks[i].IgnoreWhitespace = true
		}
	}
	stageContext := opts.IgnoreWhitespace && !opts.Staged && result.Status != "?"
	needHighlight := opts.Highlight && (len(hunks) > 0 || result.Status != "")

	published := false
	publishPreview := func() {
		if published || opts.PublishPreview == nil || result.Kind != model.DiffKindText || len(hunks) == 0 || ctx.Err() != nil {
			return
		}
		// Publish immutable hunk lines. Enhancement only writes the private copy.
		preview := result
		preview.Hunks = slices.Clone(hunks)
		for i := range preview.Hunks {
			preview.Hunks[i].Lines = slices.Clone(hunks[i].Lines)
		}
		opts.PublishPreview(preview)
		published = true
	}

	var pair sourcePair
	var loaded loadedPair
	var sourceErr error
	var oldText, newText string
	var oldTextReady, newTextReady bool
	getOldText := func() string {
		if !oldTextReady {
			oldText = string(loaded.old.data)
			oldTextReady = true
		}
		return oldText
	}
	getNewText := func() string {
		if !newTextReady {
			newText = string(loaded.next.data)
			newTextReady = true
		}
		return newText
	}

	if stageContext && len(hunks) > 0 {
		pair, sourceErr = sources()
		if sourceErr == nil {
			if hasPreloaded {
				loaded = preloaded
			} else if needHighlight {
				loaded = s.readSourcePair(ctx, repoPath, pair, s.limits.MaxFileBytes, nil)
			} else {
				loaded = s.readSourcePair(ctx, repoPath, sourcePair{old: pair.old}, s.limits.MaxFileBytes, nil)
			}
		}
		if loaded.old.data != nil && loaded.old.size <= s.limits.MaxFileBytes {
			setIndexContext(hunks, getOldText())
		}
	}
	if result.FileBytes >= 65536 || result.TotalLines >= 500 {
		publishPreview()
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if needHighlight {
		if !stageContext || len(hunks) == 0 {
			pair, sourceErr = sources()
			if sourceErr == nil {
				if hasPreloaded {
					loaded = preloaded
					if max(loaded.old.size, loaded.next.size) >= 65536 {
						publishPreview()
					}
				} else {
					loaded = s.readSourcePair(ctx, repoPath, pair, s.limits.MaxFileBytes, func(oldSize, nextSize int64) {
						if max(oldSize, nextSize) >= 65536 {
							publishPreview()
						}
					})
				}
			}
		} else if max(loaded.old.size, loaded.next.size) >= 65536 {
			publishPreview()
		}
		oldData, oldSize, oldErr := loaded.old.data, loaded.old.size, loaded.old.err
		newData, newSize, newErr := loaded.next.data, loaded.next.size, loaded.next.err
		if max(oldSize, newSize) >= 65536 || max(sourceLineCount(oldData), sourceLineCount(newData)) >= 500 {
			publishPreview()
		}
		projected := false
		if sourceErr == nil && oldErr == nil && newErr == nil &&
			max(oldSize, newSize) <= s.limits.MaxFileBytes &&
			bytes.IndexByte(oldData, 0) < 0 && bytes.IndexByte(newData, 0) < 0 {
			oldStr := getOldText()
			newStr := getNewText()
			result.OldLines, result.NewLines = sourceLinesText(oldStr), sourceLinesText(newStr)
			if !sourcesMatchHunks(&result) {
				result.OldLines, result.NewLines, oldData, newData = nil, nil, nil, nil
			} else {
				oldPath := result.OldPath
				if oldPath == "" {
					oldPath = result.Path
				}
				format := dataFormat(result.Path)
				if format != "" && pair.old.path != "" && dataFormat(pair.old.path) != format {
					format = ""
				}
				needStruct := max(oldSize, newSize) <= highlight.MaxStructureBytes
				needYAML := format == "yaml"
				needTOML := format == "toml"
				needHL := s.hl != nil
				oldExists := pair.old.path != ""
				newExists := pair.next.path != ""

				oldOpts := highlight.DocumentAnalysisOptions{
					NeedHighlight: needHL && oldData != nil,
					NeedStructure: needStruct,
					NeedYAML:      needYAML && oldExists,
					NeedTOML:      needTOML && oldExists,
					DataLimit:     int(s.limits.MaxFileBytes),
				}
				newOpts := highlight.DocumentAnalysisOptions{
					NeedHighlight: needHL && newData != nil,
					NeedStructure: needStruct,
					NeedYAML:      needYAML && newExists,
					NeedTOML:      needTOML && newExists,
					DataLimit:     int(s.limits.MaxFileBytes),
				}

				var oldAnalysis, newAnalysis highlight.DocumentAnalysis
				if len(oldData) > 0 && len(newData) > 0 {
					var wg sync.WaitGroup
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, oldAnalysis = s.analyzeSideCached(ctx, repoPath, oldPath, loaded.old, oldStr, oldOpts)
					}()
					_, newAnalysis = s.analyzeSideCached(ctx, repoPath, result.Path, loaded.next, newStr, newOpts)
					wg.Wait()
				} else {
					if oldOpts.NeedHighlight || oldOpts.NeedStructure || oldOpts.NeedYAML || oldOpts.NeedTOML {
						_, oldAnalysis = s.analyzeSideCached(ctx, repoPath, oldPath, loaded.old, oldStr, oldOpts)
					}
					if newOpts.NeedHighlight || newOpts.NeedStructure || newOpts.NeedYAML || newOpts.NeedTOML {
						_, newAnalysis = s.analyzeSideCached(ctx, repoPath, result.Path, loaded.next, newStr, newOpts)
					}
				}

				if s.hl != nil {
					result.OldTokens, result.NewTokens = oldAnalysis.Tokens, newAnalysis.Tokens
					s.hl.ProjectDiffTokens(ctx, &result, result.OldTokens, result.NewTokens)
					projected = true
				}
				if format != "" {
					result.SemanticData = compareDataPreparsed(ctx, format, oldData, newData, oldStr, newStr, oldExists, newExists, s.limits.MaxFileBytes, oldAnalysis, newAnalysis)
				}
				if needStruct {
					result.Structure = analyzeStructureDocs(ctx, &result, oldData, newData, oldAnalysis.Structure, oldAnalysis.StructureReason, newAnalysis.Structure, newAnalysis.StructureReason)
				}
			}
		}
		if max(oldSize, newSize) > min(highlight.MaxStructureBytes, s.limits.MaxFileBytes) {
			result.Structure = &model.StructuralDiff{Mode: "text", Reason: "budget"}
		}
		if s.hl != nil && !projected && result.OldTokens == nil && result.NewTokens == nil {
			s.hl.HighlightDiffDocumentsContext(ctx, &result, nil, nil)
		}
	}
	computeWordDiff(ctx, &result)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	return result, nil
}

func sourceLineCount(data []byte) int {
	count := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		count++
	}
	return count
}

func sourcesMatchHunks(diff *model.FileDiff) bool {
	match := func(source []string, line int, expected string) bool {
		return line <= 0 || line <= len(source) && source[line-1] == expected
	}
	for _, hunk := range diff.Hunks {
		for _, line := range hunk.Lines {
			if !match(diff.NewLines, line.NewLine, line.Text) {
				return false
			}
			if (line.Kind != model.DiffContext || !hunk.IgnoreWhitespace) && !match(diff.OldLines, line.OldLine, line.Text) {
				return false
			}
		}
	}
	return true
}

// Git uses postimage text for -w context. Stage against the index text so
// ignored changes, including inserted or removed spaces, stay unstaged.
func setIndexContext(hunks []model.DiffHunk, oldText string) {
	oldLines := strings.Split(oldText, "\n")
	strip := func(s string) string {
		return strings.Map(func(r rune) rune {
			switch r {
			case ' ', '\t', '\r', '\v', '\f':
				return -1
			}
			return r
		}, s)
	}
	for _, hunk := range hunks {
		for i := range hunk.Lines {
			line := &hunk.Lines[i]
			if line.Kind != model.DiffContext || line.OldLine < 1 || line.OldLine > len(oldLines) {
				continue
			}
			old := oldLines[line.OldLine-1]
			if old != line.Text && strip(old) == strip(line.Text) {
				line.IndexContext = &old
			}
		}
	}
}

func (s *Service) countUntracked(ctx context.Context, repoPath string, changes []model.FileChange) error {
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return err
	}
	defer root.Close()
	buf := make([]byte, 32*1024)
	for i := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		change := &changes[i]
		if change.Status != "?" || strings.HasSuffix(change.Path, "/") {
			continue
		}
		localPath := filepath.FromSlash(change.Path)
		info, err := root.Lstat(localPath)
		if err != nil || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := root.Readlink(localPath)
			if err != nil {
				continue
			}
			data := []byte(target)
			change.IsBinary = bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0
			if !change.IsBinary && len(data) != 0 && int64(len(data)) <= s.limits.MaxFileBytes {
				change.Additions = bytes.Count(data, []byte{'\n'})
				if data[len(data)-1] != '\n' {
					change.Additions++
				}
			}
			continue
		}
		file, err := root.Open(localPath)
		if err != nil {
			continue
		}
		limit := s.limits.MaxFileBytes
		countLines := info.Size() <= limit
		if !countLines {
			limit = 8192
		}
		var totalRead int64
		var lastByte byte
		additions := 0
		isBinary := false
		for totalRead < limit {
			want := min(int64(len(buf)), limit-totalRead)
			n, readErr := file.Read(buf[:want])
			if n > 0 {
				chunk := buf[:n]
				if totalRead < 8192 {
					checkLen := min(int64(n), 8192-totalRead)
					if bytes.IndexByte(chunk[:checkLen], 0) >= 0 {
						isBinary = true
						break
					}
				}
				if countLines {
					additions += bytes.Count(chunk, []byte{'\n'})
					lastByte = chunk[n-1]
				}
				totalRead += int64(n)
			}
			if readErr != nil {
				if readErr != io.EOF {
					isBinary = false
					additions = 0
					totalRead = 0
				}
				break
			}
		}
		file.Close()
		change.IsBinary = isBinary
		if !isBinary && totalRead > 0 && countLines {
			if lastByte != '\n' {
				additions++
			}
			change.Additions = additions
		}
	}
	return nil
}

func openWorktreeFileInfo(root *os.Root, path string, info fs.FileInfo) (io.ReadCloser, string, error) {
	path = filepath.FromSlash(path)
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(path)
		return io.NopCloser(strings.NewReader(target)), "120000", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%q is not a regular file", path)
	}
	file, err := root.Open(path)
	return file, worktreeMode(info), err
}

func worktreeMode(info fs.FileInfo) string {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return "120000"
	case info.Mode()&0o100 != 0:
		return "100755"
	default:
		return "100644"
	}
}

var hunkHeader = regexp.MustCompile("^@@ -([0-9]+)(?:,([0-9]+))? \\+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$")

func parseHunks(raw string) ([]model.DiffHunk, error) {
	var hunks []model.DiffHunk
	var hunk *model.DiffHunk
	var oldRead, newRead int
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		if strings.HasPrefix(line, "@@ ") {
			if hunk != nil && (oldRead != hunk.OldCount || newRead != hunk.NewCount) {
				return nil, fmt.Errorf("line counts do not match %q", hunk.Header)
			}
			match := hunkHeader.FindStringSubmatch(line)
			if match == nil {
				return nil, fmt.Errorf("invalid unified diff header %q", line)
			}
			ranges := [4]int{0, 1, 0, 1}
			for i, value := range match[1:] {
				if value != "" {
					number, err := strconv.Atoi(value)
					if err != nil {
						return nil, err
					}
					ranges[i] = number
				}
			}
			hunks = append(hunks, model.DiffHunk{
				Header:   line,
				OldStart: ranges[0], OldCount: ranges[1],
				NewStart: ranges[2], NewCount: ranges[3],
				Lines: make([]model.DiffLine, 0, min(ranges[1]+ranges[3], 4096)),
			})
			hunk = &hunks[len(hunks)-1]
			oldRead, newRead = 0, 0
			continue
		}
		if hunk == nil {
			continue
		}
		if line == noNewline {
			hunk.Lines = append(hunk.Lines, model.DiffLine{Kind: model.DiffMeta, Text: line})
			continue
		}
		if oldRead == hunk.OldCount && newRead == hunk.NewCount {
			hunk = nil
			continue
		}
		if line == "" {
			return nil, fmt.Errorf("missing line marker in %q", hunk.Header)
		}
		item := model.DiffLine{Text: line[1:]}
		switch line[0] {
		case ' ':
			item.Kind, item.OldLine, item.NewLine = model.DiffContext, hunk.OldStart+oldRead, hunk.NewStart+newRead
			oldRead++
			newRead++
		case '-':
			item.Kind, item.OldLine = model.DiffDeletion, hunk.OldStart+oldRead
			oldRead++
		case '+':
			item.Kind, item.NewLine = model.DiffAddition, hunk.NewStart+newRead
			newRead++
		default:
			return nil, fmt.Errorf("invalid line marker in %q", hunk.Header)
		}
		if oldRead > hunk.OldCount || newRead > hunk.NewCount {
			return nil, fmt.Errorf("unexpected lines in %q", hunk.Header)
		}
		hunk.Lines = append(hunk.Lines, item)
	}
	if hunk != nil && (oldRead != hunk.OldCount || newRead != hunk.NewCount) {
		return nil, fmt.Errorf("line counts do not match %q", hunk.Header)
	}
	return hunks, nil
}

// quoteGitPath uses Git's C-style quoting for paths containing special bytes.
func quoteGitPath(path string) string {
	if strings.IndexFunc(path, func(r rune) bool {
		return r < ' ' || r > '~' || r == '"' || r == '\\'
	}) == -1 {
		return path
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	for i := range len(path) {
		b := path[i]
		switch {
		case b >= '\a' && b <= '\r':
			quoted.WriteByte('\\')
			quoted.WriteByte("abtnvfr"[b-'\a'])
		case b == '"' || b == '\\':
			quoted.WriteByte('\\')
			quoted.WriteByte(b)
		case b < ' ' || b > '~':
			fmt.Fprintf(&quoted, "\\%03o", b)
		default:
			quoted.WriteByte(b)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}
