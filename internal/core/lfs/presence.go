package lfs

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"grove/internal/core/model"
)

// Presence describes whether an LFS-tracked file in a worktree is still a pointer or downloaded.
type Presence uint8

const (
	PresenceUnknown Presence = iota
	PresencePointer
	PresenceDownloaded
)

// CheckDiffPresence inspects the target worktree file referenced by d to determine
// whether it is an un-smudged LFS pointer or downloaded content.
func (s *Service) CheckDiffPresence(ctx context.Context, target string, d model.FileDiff) Presence {
	if (ctx != nil && ctx.Err() != nil) || target == "" {
		return PresenceUnknown
	}
	rel := filepath.FromSlash(d.Path)
	if _, _, ok := ParseDiffPointers(d); !ok || !filepath.IsLocal(rel) {
		return PresenceUnknown
	}
	path := filepath.Join(target, rel)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return PresenceUnknown
	}
	// Canonical pointers are small. Keep reads bounded even for multi-GB assets.
	const limit = 1024
	if info.Size() > limit {
		return PresenceDownloaded
	}
	file, err := os.Open(path)
	if err != nil {
		return PresenceUnknown
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return PresenceUnknown
	}
	if _, ok := ParsePointer(string(data)); ok {
		return PresencePointer
	}
	return PresenceDownloaded
}
