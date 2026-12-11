package app

import (
	"context"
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

// CheckLFSDiffPresence inspects the target worktree file via svc so both local
// and remote hosts evaluate LFS pointer presence without local FS access in UI layers.
func CheckLFSDiffPresence(ctx context.Context, svc LFSService, target string, d model.FileDiff) LFSPresence {
	if svc == nil || target == "" {
		return LFSLocalUnknown
	}
	switch svc.CheckDiffPresence(ctx, target, d) {
	case lfs.PresencePointer:
		return LFSLocalPointer
	case lfs.PresenceDownloaded:
		return LFSLocalDownloaded
	default:
		return LFSLocalUnknown
	}
}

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
