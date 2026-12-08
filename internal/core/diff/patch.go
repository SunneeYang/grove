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

	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

const noNewline = "\\ No newline at end of file"

func (s *Service) patch(ctx context.Context, repoPath string, command []string, change model.FileChange, opts DiffOptions) (model.FileDiff, error) {
	result := model.FileDiff{Kind: model.DiffKindText, Path: change.Path, OldPath: change.OldPath, Status: change.Status}
	sources := func() (sourcePair, error) { return s.patchSources(ctx, repoPath, command, change, opts.Staged) }
	if err := s.loadStructured(ctx, repoPath, &result, opts.TableDiffOptions, sources); err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	contextLines := opts.ContextLines
	if contextLines == 0 {
		contextLines = 3
	}
	if contextLines < 0 {
		return result, fmt.Errorf("diff context lines must be non-negative")
	}
	// Runner buffers stdout. Let Git write the patch to disk so collapsed
	// diffs take bounded Go memory while still reporting their exact size.
	file, err := os.CreateTemp("", "grove-diff-*")
	if err != nil {
		return result, err
	}
	defer os.Remove(file.Name())
	defer file.Close()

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
	args := slices.Concat([]string{"-c", "core.quotePath=true", "-c", "diff.suppressBlankEmpty=false"}, command, flags, []string{
		"--patch", "--unified=" + strconv.Itoa(contextLines), "--src-prefix=a/", "--dst-prefix=b/",
		"--output-indicator-new=+", "--output-indicator-old=-", "--output-indicator-context= ",
		"--line-prefix=", "--submodule=short", "--output=" + file.Name(), "--",
	}, paths)
	if _, err := s.runner.Run(ctx, repoPath, args...); err != nil {
		return result, err
	}
	header := "diff --git " + quoteGitPath("a/"+oldPath) + " " + quoteGitPath("b/"+change.Path) + "\n"
	raw, err := s.measure(ctx, file, &result, opts.Force, header)
	if err != nil || result.IsBinary || result.TooLarge {
		return result, err
	}
	return s.finishPatch(ctx, repoPath, result, raw, opts, sources)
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
	sources := func() (sourcePair, error) { return sourcePair{next: fileSource{path: change.Path}}, nil }
	if err := s.loadStructured(ctx, repoPath, &result, opts.TableDiffOptions, sources); err != nil || result.Kind == model.DiffKindImage || (result.Kind == model.DiffKindTable && strings.EqualFold(filepath.Ext(result.Path), ".xlsx")) {
		return result, err
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return result, err
	}
	defer root.Close()
	input, mode, err := openWorktreeFile(root, change.Path)
	if err != nil {
		return result, err
	}
	defer input.Close()
	source, err := s.measure(ctx, input, &result, opts.Force, "")
	if err != nil || result.IsBinary || result.TooLarge {
		return result, err
	}
	header := fmt.Sprintf("@@ -0,0 +1,%d @@", result.TotalLines)
	var raw strings.Builder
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
	return s.finishPatch(ctx, repoPath, result, raw.String(), opts, sources)
}

func (s *Service) finishPatch(ctx context.Context, repoPath string, result model.FileDiff, raw string, opts DiffOptions, sources func() (sourcePair, error)) (model.FileDiff, error) {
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
	var pair sourcePair
	var oldData []byte
	var sourceErr, oldErr error
	var oldSize int64
	if stageContext && len(hunks) > 0 {
		pair, sourceErr = sources()
		if sourceErr == nil {
			oldData, oldSize, oldErr = s.readSource(ctx, repoPath, pair.old, s.limits.MaxFileBytes)
		}
		if oldData != nil {
			setIndexContext(hunks, oldData)
		}
	}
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
	if result.FileBytes >= 65536 || result.TotalLines >= 500 {
		publishPreview()
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if opts.Highlight && (len(hunks) > 0 || result.Status != "") {
		if !stageContext || len(hunks) == 0 {
			pair, sourceErr = sources()
			if sourceErr == nil {
				oldData, oldSize, oldErr = s.readSource(ctx, repoPath, pair.old, s.limits.MaxFileBytes)
			}
		}
		var newData []byte
		var newSize int64
		var newErr error
		if sourceErr == nil {
			newData, newSize, newErr = s.readSource(ctx, repoPath, pair.next, s.limits.MaxFileBytes)
		}
		if max(oldSize, newSize) >= 65536 || max(sourceLineCount(oldData), sourceLineCount(newData)) >= 500 {
			publishPreview()
		}
		if sourceErr == nil && oldErr == nil && newErr == nil &&
			max(oldSize, newSize) <= s.limits.MaxFileBytes &&
			bytes.IndexByte(oldData, 0) < 0 && bytes.IndexByte(newData, 0) < 0 {
			result.OldLines, result.NewLines = sourceLines(oldData), sourceLines(newData)
			if !sourcesMatchHunks(&result) {
				result.OldLines, result.NewLines, oldData, newData = nil, nil, nil, nil
			} else {
				if s.hl != nil {
					result.OldTokens, result.NewTokens = s.hl.HighlightDiffDocumentsContext(ctx, &result, oldData, newData)
				}
				if format := dataFormat(result.Path); format != "" && (pair.old.path == "" || dataFormat(pair.old.path) == format) {
					result.SemanticData = compareData(ctx, format, oldData, newData, pair.old.path != "", pair.next.path != "", s.limits.MaxFileBytes)
				}
				if max(oldSize, newSize) <= highlight.MaxStructureBytes {
					result.Structure = analyzeStructure(ctx, &result, oldData, newData)
				}
			}
		}
		if max(oldSize, newSize) > min(highlight.MaxStructureBytes, s.limits.MaxFileBytes) {
			result.Structure = &model.StructuralDiff{Mode: "text", Reason: "budget"}
		}
		if s.hl != nil && result.OldTokens == nil && result.NewTokens == nil {
			s.hl.HighlightDiffDocumentsContext(ctx, &result, oldData, newData)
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
func setIndexContext(hunks []model.DiffHunk, oldData []byte) {
	oldLines := strings.Split(string(oldData), "\n")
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
	for i := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		change := &changes[i]
		if change.Status != "?" || strings.HasSuffix(change.Path, "/") {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(change.Path))
		if err != nil || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		input, _, err := openWorktreeFile(root, change.Path)
		if err != nil {
			continue
		}
		limit := s.limits.MaxFileBytes
		if info.Size() > limit {
			limit = 8192
		}
		data, err := io.ReadAll(io.LimitReader(input, limit))
		input.Close()
		if err != nil {
			continue
		}
		change.IsBinary = bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0
		if !change.IsBinary && len(data) != 0 && info.Size() <= s.limits.MaxFileBytes {
			change.Additions = bytes.Count(data, []byte{'\n'})
			if data[len(data)-1] != '\n' {
				change.Additions++
			}
		}
	}
	return nil
}

func openWorktreeFile(root *os.Root, path string) (io.ReadCloser, string, error) {
	path = filepath.FromSlash(path)
	info, err := root.Lstat(path)
	if err != nil {
		return nil, "", err
	}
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
			hunks = append(hunks, model.DiffHunk{Header: line, OldStart: ranges[0], OldCount: ranges[1], NewStart: ranges[2], NewCount: ranges[3]})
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
