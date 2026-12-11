package app

import (
	"io"
	"os"
	"path/filepath"

	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

type LFSPresence uint8

const (
	LFSLocalUnknown LFSPresence = iota
	LFSLocalPointer
	LFSLocalDownloaded
)

func CheckLFSDiffLocalPresence(target string, d model.FileDiff) LFSPresence {
	if target == "" {
		return LFSLocalUnknown
	}
	if _, _, ok := lfs.ParseDiffPointers(d); !ok || !filepath.IsLocal(d.Path) {
		return LFSLocalUnknown
	}
	path := filepath.Join(target, d.Path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return LFSLocalUnknown
	}
	// Canonical pointers are small. Keep reads bounded even for multi-GB assets.
	const limit = 1024
	if info.Size() > limit {
		return LFSLocalDownloaded
	}
	file, err := os.Open(path)
	if err != nil {
		return LFSLocalUnknown
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return LFSLocalUnknown
	}
	if _, ok := lfs.ParsePointer(string(data)); ok {
		return LFSLocalPointer
	}
	return LFSLocalDownloaded
}
