package diff

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"grove/internal/core/highlight"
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
			switch {
			case slices.Contains(command, "--base"):
				pair.old.ref = ":1:"
			case slices.Contains(command, "--theirs"):
				pair.old.ref = ":3:"
			default:
				pair.old.ref = ":2:"
			}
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
// When skipBlobFetch returns true for an OID, Phase 3 skips fetching its payload.
func (s *Service) readSourcePair(ctx context.Context, repo string, pair sourcePair, limit int64, onSize func(oldSize, nextSize int64), skipBlobFetch func(oid string, size int64) bool) loadedPair {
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

	// Phase 2: resolve git object OIDs and sizes via pooled --batch-check.
	if len(gitIndices) > 0 && hasNewlineGitSpec {
		for _, idx := range gitIndices {
			spec := sides[idx].src.ref + sides[idx].cleanPath
			*sides[idx].out = s.readGitSourceSingle(ctx, repo, spec, sides[idx].cleanPath, limit)
		}
		gitIndices = nil
	} else if len(gitIndices) > 0 {
		specs := make([]string, len(gitIndices))
		for k, idx := range gitIndices {
			specs[k] = sides[idx].src.ref + sides[idx].cleanPath
		}
		metas, err := s.runner.CatFileBatchCheck(ctx, repo, specs)
		if err != nil {
			for _, idx := range gitIndices {
				sides[idx].out.err = err
			}
			gitIndices = nil
		} else {
			for k, idx := range gitIndices {
				if k >= len(metas) {
					sides[idx].out.err = fmt.Errorf("missing git cat-file batch-check output for %q", sides[idx].cleanPath)
					continue
				}
				meta := metas[k]
				if meta.Missing {
					sides[idx].out.err = fmt.Errorf("git object not found for %q", sides[idx].cleanPath)
					continue
				}
				if !isHexHash(meta.OID) || meta.Type != "blob" || meta.Size < 0 {
					sides[idx].out.err = fmt.Errorf("invalid Git blob object for %q", sides[idx].cleanPath)
					continue
				}
				sides[idx].out.oid = meta.OID
				sides[idx].out.size = meta.Size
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

	// Phase 3 & 4: fetch unskipped git blob payloads concurrently with worktree reads.
	var fetchOIDs []string
	var fetchIndices []int
	for _, idx := range gitIndices {
		out := sides[idx].out
		if out.err != nil || out.oid == "" || out.size > limit {
			continue
		}
		if skipBlobFetch != nil && skipBlobFetch(out.oid, out.size) {
			continue
		}
		fetchIndices = append(fetchIndices, idx)
		if len(fetchOIDs) == 0 || fetchOIDs[0] != out.oid {
			fetchOIDs = append(fetchOIDs, out.oid)
		}
	}

	runPhase3 := func() {
		payloads, err := s.runner.CatFileBatch(ctx, repo, fetchOIDs, limit)
		if err != nil {
			for _, idx := range fetchIndices {
				sides[idx].out.err = err
			}
			return
		}
		blobs := make(map[string][]byte, len(fetchOIDs))
		for k, oid := range fetchOIDs {
			if k < len(payloads) {
				blobs[oid] = payloads[k]
			}
		}
		for _, idx := range fetchIndices {
			sides[idx].out.data = blobs[sides[idx].out.oid]
		}
	}

	runPhase4 := func() {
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
	}

	switch {
	case len(fetchOIDs) > 0 && len(wtIndices) > 0:
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			runPhase4()
		}()
		runPhase3()
		wg.Wait()
	case len(fetchOIDs) > 0:
		runPhase3()
	case len(wtIndices) > 0:
		runPhase4()
	}

	return res
}

func (s *Service) docAnalysisMeta(result model.FileDiff, pair sourcePair, maxSize int64) (oldPath, format string, needHL, needStruct bool) {
	oldPath = result.OldPath
	if oldPath == "" {
		oldPath = result.Path
	}
	format = dataFormat(result.Path)
	if format != "" && pair.old.path != "" && dataFormat(pair.old.path) != format {
		format = ""
	}
	needHL = s.hl != nil
	needStruct = format == "" && maxSize <= highlight.MaxStructureBytes
	return oldPath, format, needHL, needStruct
}

func (s *Service) lookupCachedDocData(result model.FileDiff, pair sourcePair, oid string, maxSize int64) ([]byte, bool) {
	oldPath, format, needHL, needStruct := s.docAnalysisMeta(result, pair, maxSize)
	style := s.hl.StyleName()
	tryPath := func(path string) ([]byte, bool) {
		if path == "" {
			return nil, false
		}
		key := docCacheKey{
			oid:        oid,
			path:       path,
			style:      style,
			needHL:     needHL,
			needStruct: needStruct,
			needYAML:   format == "yaml",
			needTOML:   format == "toml",
		}
		if cached, ok := s.docCache.get(key); ok && cached.data != nil {
			return cached.data, true
		}
		return nil, false
	}
	if pair.old.path != "" {
		if data, ok := tryPath(oldPath); ok {
			return data, true
		}
	}
	if pair.next.path != "" && (pair.old.path == "" || result.Path != oldPath) {
		if data, ok := tryPath(result.Path); ok {
			return data, true
		}
	}
	return nil, false
}

func hydrateSkippedData(loaded *loadedPair, prefetched map[string][]byte) {
	if len(prefetched) == 0 {
		return
	}
	if loaded.old.err == nil && loaded.old.oid != "" && loaded.old.data == nil {
		if data, ok := prefetched[loaded.old.oid]; ok {
			loaded.old.data = data
		}
	}
	if loaded.next.err == nil && loaded.next.oid != "" && loaded.next.data == nil {
		if data, ok := prefetched[loaded.next.oid]; ok {
			loaded.next.data = data
		}
	}
}

func (s *Service) readHighlightSources(ctx context.Context, repo string, result model.FileDiff, pair sourcePair, onSize func(oldSize, nextSize int64)) loadedPair {
	var maxSize int64
	prefetched := make(map[string][]byte, 2)
	wrappedOnSize := func(oldSize, nextSize int64) {
		maxSize = max(oldSize, nextSize)
		if onSize != nil {
			onSize(oldSize, nextSize)
		}
	}
	skipBlobFetch := func(oid string, size int64) bool {
		if data, ok := s.lookupCachedDocData(result, pair, oid, maxSize); ok {
			prefetched[oid] = data
			return true
		}
		return false
	}
	loaded := s.readSourcePair(ctx, repo, pair, s.limits.MaxFileBytes, wrappedOnSize, skipBlobFetch)
	hydrateSkippedData(&loaded, prefetched)
	return loaded
}

func (s *Service) loadStructured(ctx context.Context, repo string, result *model.FileDiff, opts DiffOptions, sources func() (sourcePair, error)) (loadedPair, bool, error) {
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
	var prefetchedTables map[string][]tableSheet
	var prefetchedData map[string][]byte
	var onSize func(oldSize, nextSize int64)
	var skipBlobFetch func(oid string, size int64) bool
	if result.Kind == model.DiffKindTable {
		// Cross-extension renames parse old and new sides under different extensions,
		// so skipBlobFetch cannot look up both OIDs under the target ext alone.
		crossExtRename := pair.old.path != "" && strings.ToLower(filepath.Ext(pair.old.path)) != ext
		if !crossExtRename {
			prefetchedTables = make(map[string][]tableSheet, 2)
			needTextSources := ext != ".xlsx" && (opts.Highlight || (opts.IgnoreWhitespace && !opts.Staged))
			var maxSize int64
			if needTextSources {
				prefetchedData = make(map[string][]byte, 2)
				onSize = func(oldSize, nextSize int64) { maxSize = max(oldSize, nextSize) }
			}
			skipBlobFetch = func(oid string, size int64) bool {
				sheets, ok := s.tableCache.get(tableCacheKey{repo: repo, oid: oid, ext: ext})
				if !ok {
					return false
				}
				if needTextSources {
					if !opts.Highlight {
						return false
					}
					data, ok := s.lookupCachedDocData(*result, pair, oid, maxSize)
					if !ok {
						return false
					}
					prefetchedData[oid] = data
				}
				prefetchedTables[oid] = sheets
				return true
			}
		}
	}
	loaded := s.readSourcePair(ctx, repo, pair, maxStructuredBytes, onSize, skipBlobFetch)
	hydrateSkippedData(&loaded, prefetchedData)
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
		result.Image = img
		result.FileBytes, result.IsBinary = max(oldSize, nextSize), ext != ".svg"
		markOverBudget := func() {
			img.TooLarge = true
			if img.Old != nil {
				img.Old.Data = nil
			}
			if img.New != nil {
				img.New.Data = nil
			}
			img.DiffPNG = nil
		}
		var downscaledOld, downscaledNew []byte
		if opts.MaxImageDim > 0 && !tooLarge && message == "" && ctx.Err() == nil {
			sideOverBudget := func(side *model.ImageSide) bool {
				return side != nil && !strings.EqualFold(side.Format, "svg") && imageDimensionsOverBudget(side.Width, side.Height)
			}
			if sideOverBudget(img.Old) || sideOverBudget(img.New) {
				markOverBudget()
			} else {
				var oldOver, newOver bool
				if img.Old != nil {
					downscaledOld, oldOver = downscaleImage(ctx, img.Old.Data, img.Old.Format, opts.MaxImageDim, false)
				}
				if !oldOver && img.New != nil && ctx.Err() == nil {
					downscaledNew, newOver = downscaleImage(ctx, img.New.Data, img.New.Format, opts.MaxImageDim, false)
				}
				if oldOver || newOver {
					markOverBudget()
				}
			}
		}
		if !img.TooLarge && message == "" && !opts.SkipPixelDiff {
			if opts.PublishPreview != nil && ctx.Err() == nil && canComparePixels(img) {
				// Snapshot before comparePixels mutates DiffPNG/ChangedPercent in Phase 2.
				preview := *result
				imgCopy := *img
				if opts.MaxImageDim > 0 {
					if imgCopy.Old != nil {
						oldCopy := *imgCopy.Old
						oldCopy.Data = downscaledOld
						imgCopy.Old = &oldCopy
					}
					if imgCopy.New != nil {
						newCopy := *imgCopy.New
						newCopy.Data = downscaledNew
						imgCopy.New = &newCopy
					}
				}
				preview.Image = &imgCopy
				opts.PublishPreview(preview)
			}
			comparePixels(ctx, img)
		}
		if opts.MaxImageDim > 0 && !img.TooLarge && message == "" && ctx.Err() == nil {
			if img.Old != nil && downscaledOld != nil {
				img.Old.Data = downscaledOld
			}
			if img.New != nil && downscaledNew != nil {
				img.New.Data = downscaledNew
			}
			if len(img.DiffPNG) > 0 {
				diffPNG, overBudget := downscaleImage(ctx, img.DiffPNG, "png", opts.MaxImageDim, true)
				if overBudget {
					markOverBudget()
				} else {
					img.DiffPNG = diffPNG
				}
			}
		}
	} else {
		table := &model.TableDiff{OldBytes: oldSize, NewBytes: nextSize, TooLarge: tooLarge, Error: message}
		if !tooLarge && message == "" {
			oldSheets, newSheets, err := s.readTablePairCached(ctx, repo, pair, loaded, prefetchedTables)
			if err == nil {
				table.Sheets, err = compareTables(ctx, oldSheets, newSheets, opts.TableDiffOptions)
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

func (s *Service) readTablePairCached(ctx context.Context, repo string, pair sourcePair, loaded loadedPair, prefetched map[string][]tableSheet) (oldSheets, newSheets []tableSheet, err error) {
	oldKey, oldCacheable := makeTableCacheKey(repo, pair.old.path, loaded.old)
	newKey, newCacheable := makeTableCacheKey(repo, pair.next.path, loaded.next)
	var oldHit, newHit bool
	if loaded.old.oid != "" && len(prefetched) > 0 {
		oldSheets, oldHit = prefetched[loaded.old.oid]
	}
	if !oldHit && oldCacheable {
		oldSheets, oldHit = s.tableCache.get(oldKey)
	}
	if loaded.next.oid != "" && len(prefetched) > 0 {
		newSheets, newHit = prefetched[loaded.next.oid]
	}
	if !newHit && newCacheable {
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
	if !oldHit && !newHit && pair.old.path != "" && pair.next.path != "" {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var err error
			oldSheets, err = readTable(gctx, loaded.old.data, pair.old.path)
			return err
		})
		g.Go(func() error {
			var err error
			newSheets, err = readTable(gctx, loaded.next.data, pair.next.path)
			return err
		})
		if err := g.Wait(); err != nil {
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
