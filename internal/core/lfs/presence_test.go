package lfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func pointerDiff(relPath string) model.FileDiff {
	lines := strings.Split(strings.TrimSuffix(pointerText(testOID, "4096"), "\n"), "\n")
	diffLines := make([]model.DiffLine, len(lines))
	for i, line := range lines {
		diffLines[i] = model.DiffLine{Kind: model.DiffAddition, Text: line}
	}
	return model.FileDiff{
		Path:  relPath,
		Hunks: []model.DiffHunk{{OldStart: 0, NewStart: 1, Lines: diffLines}},
	}
}

func TestCheckDiffPresence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	svc := NewService(nil, nil)
	ctx := context.Background()

	// Pointer file on disk.
	ptrFile := filepath.Join(dir, "assets", "hero.png")
	if err := os.MkdirAll(filepath.Dir(ptrFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ptrFile, []byte(pointerText(testOID, "4096")), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets/hero.png")); got != PresencePointer {
		t.Fatalf("pointer file: got %v, want PresencePointer", got)
	}

	// Small downloaded file (<= 1024 bytes, non-pointer content).
	smallFile := filepath.Join(dir, "assets", "small.bin")
	if err := os.WriteFile(smallFile, []byte("binary payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets/small.bin")); got != PresenceDownloaded {
		t.Fatalf("small downloaded file: got %v, want PresenceDownloaded", got)
	}

	// Large downloaded file (> 1024 bytes, hits fast size check).
	largeFile := filepath.Join(dir, "assets", "large.bin")
	if err := os.WriteFile(largeFile, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets/large.bin")); got != PresenceDownloaded {
		t.Fatalf("large downloaded file: got %v, want PresenceDownloaded", got)
	}

	// Missing file -> PresenceUnknown.
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets/missing.bin")); got != PresenceUnknown {
		t.Fatalf("missing file: got %v, want PresenceUnknown", got)
	}

	// Directory -> PresenceUnknown.
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets")); got != PresenceUnknown {
		t.Fatalf("directory: got %v, want PresenceUnknown", got)
	}

	// Symlink -> PresenceUnknown (Lstat requires regular file).
	linkPath := filepath.Join(dir, "assets", "link.png")
	if err := os.Symlink(ptrFile, linkPath); err != nil {
		t.Fatal(err)
	}
	if got := svc.CheckDiffPresence(ctx, dir, pointerDiff("assets/link.png")); got != PresenceUnknown {
		t.Fatalf("symlink: got %v, want PresenceUnknown", got)
	}

	// Non-pointer diff -> PresenceUnknown.
	nonPtr := model.FileDiff{
		Path:  "assets/hero.png",
		Hunks: []model.DiffHunk{{OldStart: 1, NewStart: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: "plain"}}}},
	}
	if got := svc.CheckDiffPresence(ctx, dir, nonPtr); got != PresenceUnknown {
		t.Fatalf("non-pointer diff: got %v, want PresenceUnknown", got)
	}

	// Empty target or canceled context -> PresenceUnknown.
	if got := svc.CheckDiffPresence(ctx, "", pointerDiff("assets/hero.png")); got != PresenceUnknown {
		t.Fatalf("empty target: got %v, want PresenceUnknown", got)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got := svc.CheckDiffPresence(canceled, dir, pointerDiff("assets/hero.png")); got != PresenceUnknown {
		t.Fatalf("canceled ctx: got %v, want PresenceUnknown", got)
	}

	// Non-local paths must be rejected (even if the target exists outside dir).
	outside := filepath.Join(filepath.Dir(dir), "outside-lfs-probe.png")
	if err := os.WriteFile(outside, []byte(pointerText(testOID, "4096")), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	for _, badPath := range []string{"../outside-lfs-probe.png", "/etc/passwd", ""} {
		if got := svc.CheckDiffPresence(ctx, dir, pointerDiff(badPath)); got != PresenceUnknown {
			t.Fatalf("non-local path %q: got %v, want PresenceUnknown", badPath, got)
		}
	}
}
