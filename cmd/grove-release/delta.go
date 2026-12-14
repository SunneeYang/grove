package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	deltaMagic    = "mygo delta 1\n"
	maxDiff       = 256 << 20
	stapledTicket = "Contents/CodeResources"
	mygoFileList  = ".mygo-files"
)

type deltaIndex struct {
	From    string       `json:"from"`
	Version string       `json:"version"`
	Entries []deltaEntry `json:"entries"`
}

type deltaEntry struct {
	Path   string `json:"path"`
	Dir    bool   `json:"dir,omitzero"`
	Link   string `json:"link,omitzero"`
	Mode   uint32 `json:"mode,omitzero"`
	Size   int64  `json:"size,omitzero"`
	SHA256 string `json:"sha256,omitzero"`
	From   string `json:"from,omitzero"`
	Data   int64  `json:"data,omitzero"`
}

// writeDelta writes a "mygo delta 1\n" binary delta turning oldDir (version from)
// into newDir (version to), matching mygo's internal/update.WriteDelta wire format.
func writeDelta(w io.Writer, from, to, oldDir, newDir string, entries []string) error {
	type oldFile struct {
		sum  string
		size int64
	}
	old := map[string]oldFile{}
	bySum := map[string]string{}
	err := filepath.WalkDir(oldDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel := relPath(oldDir, p)
		// Never copy/patch stapled notarization ticket or mygo's rewritten .mygo-files.
		if rel == stapledTicket || rel == mygoFileList {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		size, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		sum := hex.EncodeToString(h.Sum(nil))
		old[rel] = oldFile{sum: sum, size: size}
		if _, ok := bySum[sum]; !ok {
			bySum[sum] = rel
		}
		return nil
	})
	if err != nil {
		return err
	}

	if entries == nil {
		all, err := os.ReadDir(newDir)
		if err != nil {
			return err
		}
		for _, e := range all {
			entries = append(entries, e.Name())
		}
	}

	index := deltaIndex{From: from, Version: to}
	var data [][]byte
	for _, top := range entries {
		err := filepath.WalkDir(filepath.Join(newDir, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			e := deltaEntry{Path: relPath(newDir, p)}
			switch {
			case d.IsDir():
				e.Dir = true
			case d.Type()&fs.ModeSymlink != 0:
				if e.Link, err = os.Readlink(p); err != nil {
					return err
				}
				e.Link = filepath.ToSlash(e.Link)
			case d.Type().IsRegular():
				info, err := d.Info()
				if err != nil {
					return err
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				sum := sha256.Sum256(b)
				e.Mode, e.Size, e.SHA256 = uint32(info.Mode().Perm()), int64(len(b)), hex.EncodeToString(sum[:])
				o := old[e.Path]
				if o.sum == e.SHA256 {
					e.From = e.Path
				} else if src, ok := bySum[e.SHA256]; ok {
					e.From = src
				} else {
					blob := deflateBytes(b)
					if o.size > 0 && o.size <= maxDiff && len(b) <= maxDiff {
						prev, err := os.ReadFile(filepath.Join(oldDir, filepath.FromSlash(e.Path)))
						if err != nil {
							return err
						}
						if patch := bsdiffDiff(prev, b); len(patch) < len(blob) {
							e.From, blob = e.Path, patch
						}
					}
					e.Data = int64(len(blob))
					data = append(data, blob)
				}
			default:
				return fmt.Errorf("%s is not a file, directory or link", p)
			}
			index.Entries = append(index.Entries, e)
			return nil
		})
		if err != nil {
			return err
		}
	}

	js, err := json.Marshal(index)
	if err != nil {
		return err
	}
	js = deflateBytes(js)
	head := binary.AppendUvarint([]byte(deltaMagic), uint64(len(js)))
	if _, err := w.Write(append(head, js...)); err != nil {
		return err
	}
	for _, b := range data {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func relPath(dir, p string) string {
	rel, _ := filepath.Rel(dir, p)
	return filepath.ToSlash(rel)
}
