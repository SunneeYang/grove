package diff

import (
	"context"
	"fmt"
	"io"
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

// readSource returns exact size separately so callers can present limits without loading large blobs.
func (s *Service) readSource(ctx context.Context, repo string, source fileSource, limit int64) ([]byte, int64, error) {
	if source.path == "" {
		return nil, 0, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	path, err := cleanPath(source.path)
	if err != nil {
		return nil, 0, err
	}
	if source.ref != "" {
		hash, err := s.runner.Run(ctx, repo, "rev-parse", "--verify", "--end-of-options", source.ref+path)
		if err != nil {
			return nil, 0, err
		}
		hash = strings.TrimSpace(hash)
		// Resolve the object once so moving a ref cannot invalidate the size check.
		rawSize, err := s.runner.Run(ctx, repo, "cat-file", "-s", hash)
		if err != nil {
			return nil, 0, err
		}
		size, err := strconv.ParseInt(strings.TrimSpace(rawSize), 10, 64)
		if err != nil || size < 0 {
			return nil, 0, fmt.Errorf("invalid Git blob size for %q", path)
		}
		if size > limit {
			return nil, size, nil
		}
		data, err := s.runner.RunBytesLimited(ctx, repo, limit, "cat-file", "blob", hash)
		return data, size, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(path))
	if err != nil {
		return nil, 0, err
	}
	if info.Size() > limit {
		return nil, info.Size(), nil
	}
	input, _, err := openWorktreeFile(root, path)
	if err != nil {
		return nil, 0, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(data)) > limit {
		size := int64(len(data))
		if file, ok := input.(*os.File); ok {
			if info, err := file.Stat(); err == nil {
				size = max(size, info.Size())
			}
		}
		return nil, size, nil
	}
	return data, int64(len(data)), nil
}

func (s *Service) loadStructured(ctx context.Context, repo string, result *model.FileDiff, opts TableDiffOptions, sources func() (sourcePair, error)) error {
	ext := strings.ToLower(filepath.Ext(result.Path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".svg":
		result.Kind = model.DiffKindImage
	case ".xlsx", ".csv", ".tsv":
		result.Kind = model.DiffKindTable
	default:
		return nil
	}
	pair, err := sources()
	if err != nil {
		return err
	}
	old, oldSize, oldErr := s.readSource(ctx, repo, pair.old, maxStructuredBytes)
	next, nextSize, newErr := s.readSource(ctx, repo, pair.next, maxStructuredBytes)
	if err := ctx.Err(); err != nil {
		return err
	}
	// Preserve the existing LFS pointer card for recognized structured filenames.
	for _, data := range [][]byte{old, next} {
		if len(data) > 0 && len(data) <= 1024 {
			if _, ok := lfs.ParsePointer(string(data)); ok {
				result.Kind = model.DiffKindText
				return nil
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
			comparePixels(img)
		}
		result.Image = img
		result.FileBytes, result.IsBinary = max(oldSize, nextSize), ext != ".svg"
	} else {
		table := &model.TableDiff{OldBytes: oldSize, NewBytes: nextSize, TooLarge: tooLarge, Error: message}
		if !tooLarge && message == "" {
			oldSheets, err := readTable(old, pair.old.path)
			if err == nil {
				var newSheets []tableSheet
				newSheets, err = readTable(next, pair.next.path)
				if err == nil {
					table.Sheets, err = compareTables(oldSheets, newSheets, opts)
				}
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
	return nil
}
