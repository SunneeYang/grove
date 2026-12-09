package diff

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

const maxStructuredBytes = 16 << 20

type fileSource struct {
	path string
	ref  string // Empty ref reads from the worktree; ":" reads index stage zero.
}

type sourcePair struct {
	old, next fileSource
}

type loadedSource struct {
	data    []byte
	size    int64
	oid     string
	mtimeNs int64
	mode    string
	err     error
}

type loadedPair struct {
	old, next loadedSource
}

func (s *Service) patchSources(ctx context.Context, repo string, command []string, change model.FileChange, staged bool) (sourcePair, error) {
	oldPath := change.OldPath
	if oldPath == "" {
		oldPath = change.Path
	}
	pair := sourcePair{fileSource{oldPath, ":"}, fileSource{change.Path, ""}}
	switch {
	case command[0] == "--no-optional-locks":
		if staged {
			pair.old.ref, pair.next.ref = "HEAD:", ":"
		} else if change.Status == "U" {
			pair.old.ref = ":2:"
		}
	case command[1] == "show":
		hash := command[len(command)-1]
		pair.old.ref, pair.next.ref = hash+"^:", hash+":"
	case len(command) == 4:
		pair.old.ref, pair.next.ref = command[2]+":", command[3]+":"
	default:
		base, head, _ := strings.Cut(command[2], "...")
		mergeBase, err := s.runner.Run(ctx, repo, "merge-base", base, head)
		if err != nil {
			return sourcePair{}, err
		}
		pair.old.ref, pair.next.ref = strings.TrimSpace(mergeBase)+":", head+":"
	}
	switch change.Status {
	case "A":
		pair.old = fileSource{}
	case "D":
		pair.next = fileSource{}
	}
	return pair, nil
}

func (s *Service) readGitSourceSingle(ctx context.Context, repo string, spec, path string, limit int64) loadedSource {
	hash, err := s.runner.Run(ctx, repo, "rev-parse", "--verify", "--end-of-options", spec)
	if err != nil {
		return loadedSource{err: err}
	}
	hash = strings.TrimSpace(hash)
	rawSize, err := s.runner.Run(ctx, repo, "cat-file", "-s", hash)
	if err != nil {
		return loadedSource{err: err}
	}
	size, err := strconv.ParseInt(strings.TrimSpace(rawSize), 10, 64)
	if err != nil || size < 0 {
		return loadedSource{err: fmt.Errorf("invalid Git blob size for %q", path)}
	}
	if size > limit {
		return loadedSource{size: size, oid: hash}
	}
	data, err := s.runner.RunBytesLimited(ctx, repo, limit, "cat-file", "blob", hash)
	if err != nil {
		return loadedSource{size: size, oid: hash, err: err}
	}
	if data == nil {
		data = []byte{}
	}
	return loadedSource{data: data, size: size, oid: hash}
}

func readLimitedPrealloc(file *os.File, hintSize, limit int64) ([]byte, int64, error) {
	capSize := max(hintSize, 0) + 1
	if capSize > limit+1 {
		capSize = limit + 1
	}
	buf := make([]byte, 0, capSize)
	for {
		if len(buf) == cap(buf) {
			if int64(len(buf)) > limit {
				size := int64(len(buf))
				if st, err := file.Stat(); err == nil {
					size = max(size, st.Size())
				}
				return nil, size, nil
			}
			nextCap := min(int64(cap(buf))*2, limit+1)
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, err := file.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if int64(len(buf)) > limit {
			size := int64(len(buf))
			if st, statErr := file.Stat(); statErr == nil {
				size = max(size, st.Size())
			}
			return nil, size, nil
		}
		if err == io.EOF {
			return buf, int64(len(buf)), nil
		}
		if err != nil {
			return nil, 0, err
		}
	}
}

// readSourcePair resolves and reads both sides of a diff with at most 2 Git
// subprocesses (--batch-check + --batch) and a single Lstat per worktree side.
func (s *Service) readSourcePair(ctx context.Context, repo string, pair sourcePair, limit int64, onSize func(oldSize, nextSize int64)) loadedPair {
	var res loadedPair
	if err := ctx.Err(); err != nil {
		if pair.old.path != "" {
			res.old.err = err
		}
		if pair.next.path != "" {
			res.next.err = err
		}
		return res
	}

	type sideState struct {
		src       fileSource
		cleanPath string
		out       *loadedSource
		isGit     bool
		wtInfo    fs.FileInfo
	}
	sides := [2]sideState{
		{src: pair.old, out: &res.old},
		{src: pair.next, out: &res.next},
	}

	var gitIndices []int
	var wtIndices []int
	hasNewlineGitSpec := false

	for i := range sides {
		if sides[i].src.path == "" {
			continue
		}
		cleaned, err := cleanPath(sides[i].src.path)
		if err != nil {
			sides[i].out.err = err
			continue
		}
		sides[i].cleanPath = cleaned
		if sides[i].src.ref != "" {
			sides[i].isGit = true
			spec := sides[i].src.ref + cleaned
			if strings.ContainsAny(spec, "\r\n") {
				hasNewlineGitSpec = true
			}
			gitIndices = append(gitIndices, i)
		} else {
			wtIndices = append(wtIndices, i)
		}
	}

	// Phase 1: stat worktree side(s) once.
	var root *os.Root
	if len(wtIndices) > 0 {
		var err error
		root, err = os.OpenRoot(repo)
		if err != nil {
			for _, idx := range wtIndices {
				sides[idx].out.err = err
			}
			wtIndices = nil
		} else {
			defer root.Close()
			for _, idx := range wtIndices {
				info, err := root.Lstat(filepath.FromSlash(sides[idx].cleanPath))
				if err != nil {
					sides[idx].out.err = err
					continue
				}
				sides[idx].wtInfo = info
				sides[idx].out.size = info.Size()
				sides[idx].out.mode = worktreeMode(info)
				if info.Mode().IsRegular() {
					sides[idx].out.mtimeNs = info.ModTime().UnixNano()
				}
			}
		}
	}

	// Phase 2: resolve git object OIDs and sizes in a single --batch-check call.
	if len(gitIndices) > 0 && hasNewlineGitSpec {
		for _, idx := range gitIndices {
			spec := sides[idx].src.ref + sides[idx].cleanPath
			*sides[idx].out = s.readGitSourceSingle(ctx, repo, spec, sides[idx].cleanPath, limit)
		}
		gitIndices = nil
	} else if len(gitIndices) > 0 {
		var stdin bytes.Buffer
		for _, idx := range gitIndices {
			stdin.WriteString(sides[idx].src.ref)
			stdin.WriteString(sides[idx].cleanPath)
			stdin.WriteByte('\n')
		}
		out, err := s.runner.RunWithStdin(ctx, repo, stdin.Bytes(), "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
		if err != nil {
			for _, idx := range gitIndices {
				sides[idx].out.err = err
			}
			gitIndices = nil
		} else {
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			for k, idx := range gitIndices {
				if k >= len(lines) {
					sides[idx].out.err = fmt.Errorf("missing git cat-file batch-check output for %q", sides[idx].cleanPath)
					continue
				}
				line := lines[k]
				if strings.HasSuffix(line, " missing") {
					sides[idx].out.err = fmt.Errorf("git object not found for %q", sides[idx].cleanPath)
					continue
				}
				fields := strings.Fields(line)
				if len(fields) != 3 || !isHexHash(fields[0]) || fields[1] != "blob" {
					sides[idx].out.err = fmt.Errorf("invalid Git blob object for %q", sides[idx].cleanPath)
					continue
				}
				size, parseErr := strconv.ParseInt(fields[2], 10, 64)
				if parseErr != nil || size < 0 {
					sides[idx].out.err = fmt.Errorf("invalid Git blob size for %q", sides[idx].cleanPath)
					continue
				}
				sides[idx].out.oid = fields[0]
				sides[idx].out.size = size
			}
		}
	}

	if onSize != nil {
		onSize(res.old.size, res.next.size)
	}
	if err := ctx.Err(); err != nil {
		for i := range sides {
			if sides[i].src.path != "" && sides[i].out.err == nil {
				sides[i].out.err = err
			}
		}
		return res
	}

	// Phase 3: fetch git blob payloads for OIDs within limit in a single --batch call.
	if len(gitIndices) > 0 {
		var fetchOIDs []string
		var fetchIndices []int
		for _, idx := range gitIndices {
			out := sides[idx].out
			if out.err != nil || out.oid == "" || out.size > limit {
				continue
			}
			fetchIndices = append(fetchIndices, idx)
			if len(fetchOIDs) == 0 || fetchOIDs[0] != out.oid {
				fetchOIDs = append(fetchOIDs, out.oid)
			}
		}
		if len(fetchOIDs) > 0 {
			var stdin bytes.Buffer
			for _, oid := range fetchOIDs {
				stdin.WriteString(oid)
				stdin.WriteByte('\n')
			}
			out, err := s.runner.RunWithStdin(ctx, repo, stdin.Bytes(), "cat-file", "--batch")
			if err != nil {
				for _, idx := range fetchIndices {
					sides[idx].out.err = err
				}
			} else {
				blobs := make(map[string][]byte, len(fetchOIDs))
				pos := 0
				for _, oid := range fetchOIDs {
					nl := strings.IndexByte(out[pos:], '\n')
					if nl < 0 {
						err = fmt.Errorf("truncated git cat-file batch header")
						break
					}
					header := out[pos : pos+nl]
					pos += nl + 1
					fields := strings.Fields(header)
					if len(fields) != 3 || fields[0] != oid || fields[1] != "blob" {
						err = fmt.Errorf("unexpected git cat-file batch header %q", header)
						break
					}
					sz, parseErr := strconv.ParseInt(fields[2], 10, 64)
					if parseErr != nil || sz < 0 || sz > limit || pos+int(sz) > len(out) {
						err = fmt.Errorf("invalid git cat-file batch payload size")
						break
					}
					data := make([]byte, sz)
					copy(data, out[pos:pos+int(sz)])
					blobs[oid] = data
					pos += int(sz)
					if pos < len(out) && out[pos] == '\n' {
						pos++
					}
				}
				for _, idx := range fetchIndices {
					if err != nil {
						sides[idx].out.err = err
					} else {
						sides[idx].out.data = blobs[sides[idx].out.oid]
					}
				}
			}
		}
	}

	// Phase 4: read worktree side(s) within limit using the already-captured Lstat info.
	for _, idx := range wtIndices {
		out := sides[idx].out
		info := sides[idx].wtInfo
		if out.err != nil || info == nil || out.size > limit {
			continue
		}
		localPath := filepath.FromSlash(sides[idx].cleanPath)
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := root.Readlink(localPath)
			if err != nil {
				out.err = err
				continue
			}
			out.size = int64(len(target))
			if out.size <= limit {
				out.data = []byte(target)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			out.err = fmt.Errorf("%q is not a regular file", localPath)
			continue
		}
		file, err := root.Open(localPath)
		if err != nil {
			out.err = err
			continue
		}
		data, size, err := readLimitedPrealloc(file, info.Size(), limit)
		file.Close()
		out.data, out.size, out.err = data, size, err
	}

	return res
}

func (s *Service) loadStructured(ctx context.Context, repo string, result *model.FileDiff, opts TableDiffOptions, sources func() (sourcePair, error)) (loadedPair, bool, error) {
	ext := strings.ToLower(filepath.Ext(result.Path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".svg":
		result.Kind = model.DiffKindImage
	case ".xlsx", ".csv", ".tsv":
		result.Kind = model.DiffKindTable
	default:
		return loadedPair{}, false, nil
	}
	pair, err := sources()
	if err != nil {
		return loadedPair{}, false, err
	}
	loaded := s.readSourcePair(ctx, repo, pair, maxStructuredBytes, nil)
	if err := ctx.Err(); err != nil {
		return loadedPair{}, false, err
	}
	old, oldSize, oldErr := loaded.old.data, loaded.old.size, loaded.old.err
	next, nextSize, newErr := loaded.next.data, loaded.next.size, loaded.next.err
	// Preserve the existing LFS pointer card for recognized structured filenames.
	for _, data := range [][]byte{old, next} {
		if len(data) > 0 && len(data) <= 1024 {
			if _, ok := lfs.ParsePointer(string(data)); ok {
				result.Kind = model.DiffKindText
				return loaded, true, nil
			}
		}
	}
	tooLarge := max(oldSize, nextSize) > maxStructuredBytes
	message := ""
	if oldErr != nil {
		message = oldErr.Error()
	} else if newErr != nil {
		message = newErr.Error()
	}
	if result.Kind == model.DiffKindImage {
		img := &model.ImageDiff{TooLarge: tooLarge, Error: message}
		if pair.old.path != "" && oldErr == nil {
			img.Old = imageSide(old, oldSize, pair.old.path)
		}
		if pair.next.path != "" && newErr == nil {
			img.New = imageSide(next, nextSize, pair.next.path)
		}
		if !tooLarge && message == "" {
			comparePixels(ctx, img)
		}
		result.Image = img
		result.FileBytes, result.IsBinary = max(oldSize, nextSize), ext != ".svg"
	} else {
		table := &model.TableDiff{OldBytes: oldSize, NewBytes: nextSize, TooLarge: tooLarge, Error: message}
		if !tooLarge && message == "" {
			oldSheets, newSheets, err := s.readTablePairCached(ctx, repo, pair, loaded)
			if err == nil {
				table.Sheets, err = compareTables(ctx, oldSheets, newSheets, opts)
			}
			if err != nil {
				table.Error = err.Error()
			}
		}
		result.Table = table
		if ext == ".xlsx" {
			result.FileBytes, result.IsBinary = max(oldSize, nextSize), true
		}
	}
	return loaded, true, nil
}

func (s *Service) readTablePairCached(ctx context.Context, repo string, pair sourcePair, loaded loadedPair) (oldSheets, newSheets []tableSheet, err error) {
	oldKey, oldCacheable := makeTableCacheKey(repo, pair.old.path, loaded.old)
	newKey, newCacheable := makeTableCacheKey(repo, pair.next.path, loaded.next)
	var oldHit, newHit bool
	if oldCacheable {
		oldSheets, oldHit = s.tableCache.get(oldKey)
	}
	if newCacheable {
		newSheets, newHit = s.tableCache.get(newKey)
	}
	if !oldHit && !newHit &&
		strings.EqualFold(filepath.Ext(pair.old.path), ".xlsx") &&
		strings.EqualFold(filepath.Ext(pair.next.path), ".xlsx") &&
		len(loaded.old.data) > 0 && len(loaded.next.data) > 0 {
		oldSheets, newSheets, err = readXLSXPair(ctx, loaded.old.data, loaded.next.data)
		if err != nil {
			return nil, nil, err
		}
		if oldCacheable {
			s.tableCache.put(oldKey, oldSheets, estimateTableBytes(oldSheets))
		}
		if newCacheable {
			s.tableCache.put(newKey, newSheets, estimateTableBytes(newSheets))
		}
		return oldSheets, newSheets, nil
	}
	if !oldHit {
		oldSheets, err = readTable(ctx, loaded.old.data, pair.old.path)
		if err != nil {
			return nil, nil, err
		}
		if oldCacheable {
			s.tableCache.put(oldKey, oldSheets, estimateTableBytes(oldSheets))
		}
	}
	if !newHit {
		newSheets, err = readTable(ctx, loaded.next.data, pair.next.path)
		if err != nil {
			return nil, nil, err
		}
		if newCacheable {
			s.tableCache.put(newKey, newSheets, estimateTableBytes(newSheets))
		}
	}
	return oldSheets, newSheets, nil
}
