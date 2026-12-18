package diff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"grove/internal/core/model"
)

// Reviewer is optional on older peers. Only summaries cross the wire. A
// missing digest means that this side of the file could not be verified.
type Reviewer interface {
	ReviewChanges(context.Context, string, ReviewOptions) (Review, error)
}

type ReviewOptions struct {
	Path                     string // filter only; never passed to Git or used as a filesystem path
	StagedOnly, UnstagedOnly bool
}

func (o ReviewOptions) Includes(f model.FileChange) bool {
	return (o.Path == "" || o.Path == f.Path) && (!o.StagedOnly || f.Staged) && (!o.UnstagedOnly || !f.Staged)
}

type Review struct {
	Index string
	Files []ReviewedFile
}

type ReviewedFile struct {
	Change  model.FileChange
	Digest  string
	Hunks   int
	Problem string
	// An untracked binary cannot be previewed or staged. A separate stamp
	// lets merge abort verify that an unrelated file has not changed.
	UntrackedDigest string `json:",omitempty"`
}

// ReviewChanges binds the index to all tracked modes, stages and object IDs,
// excluding mutable stat data. Each file also has its own independent stamp
// so editing a different file cannot invalidate a single-path write.
func (s *Service) ReviewChanges(ctx context.Context, repo string, opt ReviewOptions) (Review, error) {
	files, err := s.ListChanges(ctx, repo)
	if err != nil {
		return Review{}, err
	}
	index, err := s.runner.RunBytes(ctx, repo, "ls-files", "--stage", "-z")
	if err != nil {
		return Review{}, err
	}
	out := Review{Index: fmt.Sprintf("%x", sha256.Sum256(index))}
	entries := map[string][]byte{}
	for _, f := range files {
		if !utf8.ValidString(f.Path) || !utf8.ValidString(f.OldPath) {
			return Review{}, fmt.Errorf("unsupported file name encoding")
		}
		entries[f.Path] = nil
		if f.OldPath != "" {
			entries[f.OldPath] = nil
		}
	}
	for record := range bytes.SplitSeq(index, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		_, name, ok := bytes.Cut(record, []byte{'\t'})
		if !ok {
			return Review{}, fmt.Errorf("invalid Git index entry")
		}
		if _, ok := entries[string(name)]; ok {
			entries[string(name)] = append(entries[string(name)], record...)
		}
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return Review{}, err
	}
	defer root.Close()
	for _, f := range files {
		if !opt.Includes(f) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Review{}, err
		}
		v := ReviewedFile{Change: f, Hunks: -1}
		d, err := s.GetFileDiff(ctx, repo, f.Path, DiffOptions{Staged: f.Staged, KnownStatus: f.Status, KnownOldPath: f.OldPath, KnownConflictCode: f.ConflictCode, SkipPixelDiff: true, SkipConflictComparison: true})
		switch {
		case err != nil || d.Path != f.Path:
			v.Problem = "unavailable"
		case d.Truncated || d.TooLarge || d.Image != nil && d.Image.TooLarge || d.Table != nil && d.Table.TooLarge:
			v.Problem = "truncated"
		case d.Image != nil && d.Image.Error != "" || d.Table != nil && d.Table.Error != "":
			v.Problem = "media"
		case d.IsBinary && d.Image == nil && d.Table == nil:
			v.Problem = "binary"
			if f.Status == "?" && !f.Staged && len(entries[f.Path]) == 0 {
				h := sha256.New()
				if hashWorkingFile(ctx, root, f, h) {
					v.UntrackedDigest = fmt.Sprintf("%x", h.Sum(nil))
				}
			}
		default:
			h := sha256.New()
			h.Write(entries[f.Path])
			h.Write([]byte{0})
			h.Write(entries[f.OldPath])
			if f.Staged || hashWorkingFile(ctx, root, f, h) {
				v.Digest = fmt.Sprintf("%x", h.Sum(nil))
				if !d.IsBinary {
					v.Hunks = len(d.Hunks)
				}
			} else {
				v.Problem = "unavailable"
			}
		}
		out.Files = append(out.Files, v)
	}
	return out, ctx.Err()
}

// Hash the actual bytes, including context outside the patch. Never follow
// symlinks or attempt to consume a device, directory or pipe.
func hashWorkingFile(ctx context.Context, root *os.Root, change model.FileChange, h io.Writer) bool {
	name := filepath.FromSlash(change.Path)
	info, err := root.Lstat(name)
	if change.Status == "D" {
		return os.IsNotExist(err)
	}
	if change.Status == "U" && os.IsNotExist(err) {
		_, _ = h.Write([]byte("\x00missing\x00"))
		return true
	}
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return false
	}
	fmt.Fprintf(h, "\x00%d\x00", info.Mode())
	buf := make([]byte, 32768)
	for ctx.Err() == nil {
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err != nil {
			return err == io.EOF
		}
	}
	return false
}
