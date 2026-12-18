package diff

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"grove/internal/config"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

const noNewline = "\\ No newline at end of file"

var (
	diffGitPrefix      = []byte("diff --git ")
	binaryFilesPrefix  = []byte("Binary files ")
	gitBinaryPatchLine = []byte("GIT binary patch\n")
)

type asyncSourceLoad struct {
	done   chan struct{}
	cancel context.CancelFunc
	pair   sourcePair
	loaded loadedPair
	err    error
}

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
	preloaded, hasPreloaded, err := s.loadStructured(ctx, repoPath, &result, opts, sources)
	if err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	if result.Kind == model.DiffKindTable && result.Table != nil && opts.PublishPreview != nil && ctx.Err() == nil {
		opts.PublishPreview(result)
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

	var asyncLoad *asyncSourceLoad
	if opts.Highlight && !hasPreloaded {
		srcCtx, srcCancel := context.WithCancel(ctx)
		asyncLoad = &asyncSourceLoad{done: make(chan struct{}), cancel: srcCancel}
		defer func() {
			srcCancel()
			<-asyncLoad.done
		}()
		snap := result
		go func() {
			defer close(asyncLoad.done)
			pair, err := s.patchSources(srcCtx, repoPath, command, change, opts.Staged)
			if err != nil {
				asyncLoad.err = err
				return
			}
			asyncLoad.pair = pair
			asyncLoad.loaded = s.readHighlightSources(srcCtx, repoPath, snap, pair, nil)
		}()
	}

	mw := newMeasureWriter(ctx, &result, s.limits, opts.Force, header)
	args := slices.Concat(baseArgs, []string{"--"}, paths)
	if err := s.runner.RunTo(ctx, repoPath, mw, args...); err != nil {
		return result, err
	}
	raw := mw.finish()
	if result.IsBinary || result.TooLarge {
		return result, nil
	}
	return s.finishPatch(ctx, repoPath, result, raw, opts, sources, preloaded, hasPreloaded, asyncLoad)
}

type measureWriter struct {
	ctx         context.Context
	result      *model.FileDiff
	maxBytes    int64
	maxLines    int
	force       bool
	header      []byte
	prefixCap   int
	selected    bool
	atLineStart bool
	head        []byte
	raw         strings.Builder
}

func newMeasureWriter(ctx context.Context, result *model.FileDiff, limits config.DiffConfig, force bool, header string) *measureWriter {
	hdr := []byte(header)
	prefixCap := 0
	if len(hdr) > 0 {
		prefixCap = max(len(hdr)+1, len(gitBinaryPatchLine)+1)
	}
	return &measureWriter{
		ctx:         ctx,
		result:      result,
		maxBytes:    limits.MaxFileBytes,
		maxLines:    limits.MaxFileLines,
		force:       force,
		header:      hdr,
		prefixCap:   prefixCap,
		selected:    len(hdr) == 0,
		atLineStart: true,
	}
}

func (w *measureWriter) consume(seg []byte, lineStart bool) {
	if len(seg) == 0 {
		return
	}
	if lineStart && len(w.header) > 0 && len(seg) >= len(diffGitPrefix) && seg[0] == 'd' && bytes.HasPrefix(seg, diffGitPrefix) {
		w.selected = bytes.Equal(seg, w.header)
	}
	if !w.selected {
		return
	}
	w.result.FileBytes += int64(len(seg))
	if lineStart {
		w.result.TotalLines++
	}
	if !w.result.IsBinary {
		if bytes.IndexByte(seg, 0) >= 0 ||
			(lineStart && len(w.header) > 0 &&
				((len(seg) >= len(binaryFilesPrefix) && seg[0] == 'B' && bytes.HasPrefix(seg, binaryFilesPrefix)) ||
					(len(seg) == len(gitBinaryPatchLine) && seg[0] == 'G' && bytes.Equal(seg, gitBinaryPatchLine)))) {
			w.result.IsBinary = true
		}
	}
	if !w.force && !w.result.TooLarge && (w.result.FileBytes > w.maxBytes || w.result.TotalLines > w.maxLines) {
		w.result.TooLarge, w.result.Truncated = true, true
	}
	if w.result.IsBinary || w.result.TooLarge {
		if w.raw.Len() > 0 {
			w.raw.Reset()
		}
		return
	}
	if w.raw.Len() == 0 {
		w.raw.Grow(4096)
	}
	w.raw.Write(seg)
}

func (w *measureWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	total := len(p)
	for len(p) > 0 {
		if !w.atLineStart {
			nl := bytes.IndexByte(p, '\n')
			if nl < 0 {
				w.consume(p, false)
				return total, nil
			}
			w.consume(p[:nl+1], false)
			p = p[nl+1:]
			w.atLineStart = true
			continue
		}
		if w.prefixCap == 0 {
			nl := bytes.IndexByte(p, '\n')
			if nl < 0 {
				w.consume(p, true)
				w.atLineStart = false
				return total, nil
			}
			w.consume(p[:nl+1], true)
			p = p[nl+1:]
			continue
		}
		if len(w.head) > 0 {
			need := w.prefixCap - len(w.head)
			scan := p
			if len(scan) > need {
				scan = scan[:need]
			}
			if nl := bytes.IndexByte(scan, '\n'); nl >= 0 {
				w.head = append(w.head, p[:nl+1]...)
				p = p[nl+1:]
				w.consume(w.head, true)
				w.head = w.head[:0]
				w.atLineStart = true
				continue
			}
			if len(p) >= need {
				w.head = append(w.head, p[:need]...)
				p = p[need:]
				w.consume(w.head, true)
				w.head = w.head[:0]
				w.atLineStart = false
				continue
			}
			w.head = append(w.head, p...)
			return total, nil
		}
		nl := bytes.IndexByte(p, '\n')
		if nl >= 0 {
			w.consume(p[:nl+1], true)
			p = p[nl+1:]
			continue
		}
		if len(p) >= w.prefixCap {
			w.consume(p, true)
			w.atLineStart = false
			return total, nil
		}
		w.head = append(w.head, p...)
		return total, nil
	}
	return total, nil
}

func (w *measureWriter) finish() string {
	if len(w.head) > 0 {
		w.consume(w.head, true)
		w.head = w.head[:0]
	}
	if w.result.IsBinary || w.result.TooLarge {
		return ""
	}
	return w.raw.String()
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

// measure streams input through measureWriter in bounded memory.
func (s *Service) measure(ctx context.Context, input io.Reader, result *model.FileDiff, force bool, header string) (string, error) {
	mw := newMeasureWriter(ctx, result, s.limits, force, header)
	buf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(mw, input, buf); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return mw.finish(), nil
}

func (s *Service) untrackedDiff(ctx context.Context, repoPath string, change model.FileChange, opts DiffOptions) (model.FileDiff, error) {
	result := model.FileDiff{Kind: model.DiffKindText, Path: change.Path, Status: change.Status}
	sources := memoSources(func() (sourcePair, error) { return sourcePair{next: fileSource{path: change.Path}}, nil })
	preloaded, hasPreloaded, err := s.loadStructured(ctx, repoPath, &result, opts, sources)
	if err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	if result.Kind == model.DiffKindTable && result.Table != nil && opts.PublishPreview != nil && ctx.Err() == nil {
		opts.PublishPreview(result)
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
	return s.finishPatch(ctx, repoPath, result, raw.String(), opts, sources, preloaded, hasPreloaded, nil)
}

func (s *Service) analyzeSideCached(ctx context.Context, repoPath, path string, src loadedSource, text string, opts highlight.DocumentAnalysisOptions) highlight.DocumentAnalysis {
	style := s.hl.StyleName()
	key, cacheable := makeDocCacheKey(repoPath, path, style, src, opts)
	if cacheable {
		if cached, ok := s.docCache.get(key); ok {
			analysis := cached.analysis
			analysis.Tokens = slices.Clone(analysis.Tokens)
			return analysis
		}
	}
	analysis := highlight.AnalyzeDocument(ctx, s.hl, path, src.data, text, opts)
	canStore := cacheable && ctx.Err() == nil &&
		(!opts.NeedHighlight || analysis.Tokens != nil) &&
		(!opts.NeedStructure || analysis.StructureReason != "budget" || len(src.data) > highlight.MaxStructureBytes || sourceLineCount(src.data) > 10_000)
	if canStore {
		stored := cachedDoc{analysis: analysis}
		if src.oid != "" {
			stored.data = src.data
		}
		s.docCache.put(key, stored, estimateDocBytes(len(src.data), stored))
		resAnalysis := analysis
		resAnalysis.Tokens = slices.Clone(analysis.Tokens)
		return resAnalysis
	}
	return analysis
}

func (s *Service) finishPatch(ctx context.Context, repoPath string, result model.FileDiff, raw string, opts DiffOptions, sources func() (sourcePair, error), preloaded loadedPair, hasPreloaded bool, asyncLoad *asyncSourceLoad) (model.FileDiff, error) {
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
		if opts.OmitFullDocument {
			preview.Raw = ""
			preview.OldLines = nil
			preview.NewLines = nil
			preview.OldTokens = nil
			preview.NewTokens = nil
		}
		opts.PublishPreview(preview)
		published = true
	}

	var pair sourcePair
	var loaded loadedPair
	var sourceErr error
	asyncConsumed := false
	consumeAsync := func() {
		if asyncConsumed || asyncLoad == nil {
			return
		}
		<-asyncLoad.done
		pair, loaded, sourceErr = asyncLoad.pair, asyncLoad.loaded, asyncLoad.err
		asyncConsumed = true
	}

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
		if hasPreloaded {
			pair, sourceErr = sources()
			if sourceErr == nil {
				loaded = preloaded
			}
		} else if asyncLoad != nil {
			consumeAsync()
		} else {
			pair, sourceErr = sources()
			if sourceErr == nil {
				if needHighlight {
					loaded = s.readHighlightSources(ctx, repoPath, result, pair, nil)
				} else {
					loaded = s.readSourcePair(ctx, repoPath, sourcePair{old: pair.old}, s.limits.MaxFileBytes, nil, nil)
				}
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
	wordDiffDone := false
	if needHighlight {
		if !stageContext || len(hunks) == 0 {
			if hasPreloaded {
				pair, sourceErr = sources()
				if sourceErr == nil {
					loaded = preloaded
					if max(loaded.old.size, loaded.next.size) >= 65536 {
						publishPreview()
					}
				}
			} else if asyncLoad != nil {
				consumeAsync()
			} else {
				pair, sourceErr = sources()
				if sourceErr == nil {
					loaded = s.readHighlightSources(ctx, repoPath, result, pair, func(oldSize, nextSize int64) {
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
		oldPath, format, needHL, needStruct := s.docAnalysisMeta(result, pair, max(oldSize, newSize))
		if sourceErr == nil && oldErr == nil && newErr == nil &&
			max(oldSize, newSize) <= s.limits.MaxFileBytes &&
			bytes.IndexByte(oldData, 0) < 0 && bytes.IndexByte(newData, 0) < 0 {
			oldStr := getOldText()
			newStr := getNewText()
			result.OldLines, result.NewLines = sourceLinesText(oldStr), sourceLinesText(newStr)
			if !sourcesMatchHunks(&result) {
				result.OldLines, result.NewLines, oldData, newData = nil, nil, nil, nil
			} else {
				needYAML := format == "yaml"
				needTOML := format == "toml"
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
						oldAnalysis = s.analyzeSideCached(ctx, repoPath, oldPath, loaded.old, oldStr, oldOpts)
					}()
					newAnalysis = s.analyzeSideCached(ctx, repoPath, result.Path, loaded.next, newStr, newOpts)
					wg.Wait()
				} else {
					if oldOpts.NeedHighlight || oldOpts.NeedStructure || oldOpts.NeedYAML || oldOpts.NeedTOML {
						oldAnalysis = s.analyzeSideCached(ctx, repoPath, oldPath, loaded.old, oldStr, oldOpts)
					}
					if newOpts.NeedHighlight || newOpts.NeedStructure || newOpts.NeedYAML || newOpts.NeedTOML {
						newAnalysis = s.analyzeSideCached(ctx, repoPath, result.Path, loaded.next, newStr, newOpts)
					}
				}

				if s.hl != nil {
					result.OldTokens, result.NewTokens = oldAnalysis.Tokens, newAnalysis.Tokens
					projected = true
				}
				wordDiffDone = true

				var semanticData *model.SemanticDataDiff
				var structure *model.StructuralDiff
				var scopeLabels []string
				var postWG sync.WaitGroup
				if format != "" {
					postWG.Add(1)
					go func() {
						defer postWG.Done()
						semanticData = compareDataPreparsed(ctx, format, oldData, newData, oldStr, newStr, oldExists, newExists, s.limits.MaxFileBytes, oldAnalysis, newAnalysis)
					}()
				}
				if needStruct {
					postWG.Add(1)
					go func() {
						defer postWG.Done()
						structure, scopeLabels = analyzeStructureDocsWithLabels(ctx, &result, oldData, newData, oldAnalysis.Structure, oldAnalysis.StructureReason, newAnalysis.Structure, newAnalysis.StructureReason)
					}()
				}
				if s.hl != nil {
					s.hl.ProjectDiffTokens(ctx, &result, result.OldTokens, result.NewTokens)
				}
				computeWordDiff(ctx, &result)
				postWG.Wait()

				if format != "" {
					result.SemanticData = semanticData
				}
				if needStruct {
					result.Structure = structure
					for i, label := range scopeLabels {
						result.Hunks[i].Scope = label
					}
				}
			}
		}
		if format == "" && max(oldSize, newSize) > min(highlight.MaxStructureBytes, s.limits.MaxFileBytes) {
			result.Structure = &model.StructuralDiff{Mode: "text", Reason: "budget"}
		}
		if s.hl != nil && !projected && result.OldTokens == nil && result.NewTokens == nil {
			s.hl.HighlightDiffDocumentsContext(ctx, &result, nil, nil)
		}
	}
	if !wordDiffDone && result.Status != "U" {
		computeWordDiff(ctx, &result)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if opts.OmitFullDocument {
		result.Raw = ""
		result.OldLines = nil
		result.NewLines = nil
		result.OldTokens = nil
		result.NewTokens = nil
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
	indices := make([]int, 0, len(changes))
	for i := range changes {
		if changes[i].Status == "?" && !strings.HasSuffix(changes[i].Path, "/") {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return nil
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return err
	}
	defer root.Close()

	countOne := func(change *model.FileChange, buf []byte) {
		localPath := filepath.FromSlash(change.Path)
		info, err := root.Lstat(localPath)
		if err != nil || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := root.Readlink(localPath)
			if err != nil {
				return
			}
			data := []byte(target)
			change.IsBinary = bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0
			if !change.IsBinary && len(data) != 0 && int64(len(data)) <= s.limits.MaxFileBytes {
				change.Additions = bytes.Count(data, []byte{'\n'})
				if data[len(data)-1] != '\n' {
					change.Additions++
				}
			}
			return
		}
		file, err := root.Open(localPath)
		if err != nil {
			return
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

	if len(indices) <= 4 {
		buf := make([]byte, 32*1024)
		for _, idx := range indices {
			if err := ctx.Err(); err != nil {
				return err
			}
			countOne(&changes[idx], buf)
		}
		return nil
	}

	workers := min(max(runtime.GOMAXPROCS(0), 4), 8, len(indices))
	var next atomic.Int64
	var wg sync.WaitGroup
	runWorker := func() {
		buf := make([]byte, 32*1024)
		for {
			if ctx.Err() != nil {
				return
			}
			pos := int(next.Add(1) - 1)
			if pos >= len(indices) {
				return
			}
			countOne(&changes[indices[pos]], buf)
		}
	}
	for w := range workers - 1 {
		_ = w
		wg.Add(1)
		go func() {
			defer wg.Done()
			runWorker()
		}()
	}
	runWorker()
	wg.Wait()
	return ctx.Err()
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
