package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestCheckLFSDiffLocalPresence(t *testing.T) {
	t.Parallel()
	const sampleOID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	pointerText := "version https://git-lfs.github.com/spec/v1\noid sha256:" + sampleOID + "\nsize 2048\n"

	pointerDiff := func(path string) model.FileDiff {
		return model.FileDiff{
			Path: path,
			Hunks: []model.DiffHunk{{
				OldStart: 1,
				NewStart: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1"},
					{Kind: model.DiffAddition, Text: "oid sha256:" + sampleOID},
					{Kind: model.DiffAddition, Text: "size 2048"},
				},
			}},
		}
	}

	root := t.TempDir()

	// Pointer file on disk -> LFSLocalPointer.
	writeWorkflowFile(t, root, "assets/pointer.bin", pointerText)
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/pointer.bin")); got != LFSLocalPointer {
		t.Fatalf("pointer file = %v, want LFSLocalPointer", got)
	}

	// Small non-pointer file on disk -> LFSLocalDownloaded.
	writeWorkflowFile(t, root, "assets/small.bin", "actual binary payload")
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/small.bin")); got != LFSLocalDownloaded {
		t.Fatalf("small downloaded file = %v, want LFSLocalDownloaded", got)
	}

	// Large file (>1024 bytes) short-circuits without full read -> LFSLocalDownloaded.
	writeWorkflowFile(t, root, "assets/large.bin", strings.Repeat("A", 2048))
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/large.bin")); got != LFSLocalDownloaded {
		t.Fatalf("large downloaded file = %v, want LFSLocalDownloaded", got)
	}

	// Missing file -> LFSLocalUnknown.
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/missing.bin")); got != LFSLocalUnknown {
		t.Fatalf("missing file = %v, want LFSLocalUnknown", got)
	}

	// Non-regular file (directory and symlink) -> LFSLocalUnknown.
	if err := os.MkdirAll(filepath.Join(root, "assets/dir.bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/dir.bin")); got != LFSLocalUnknown {
		t.Fatalf("directory = %v, want LFSLocalUnknown", got)
	}
	if err := os.Symlink(filepath.Join(root, "assets/pointer.bin"), filepath.Join(root, "assets/link.bin")); err != nil {
		t.Fatal(err)
	}
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("assets/link.bin")); got != LFSLocalUnknown {
		t.Fatalf("symlink = %v, want LFSLocalUnknown", got)
	}

	// Path traversal or non-local path -> LFSLocalUnknown.
	if got := CheckLFSDiffLocalPresence(root, pointerDiff("../escape.bin")); got != LFSLocalUnknown {
		t.Fatalf("non-local path = %v, want LFSLocalUnknown", got)
	}

	// Non-pointer diff -> LFSLocalUnknown.
	plainDiff := model.FileDiff{
		Path: "assets/pointer.bin",
		Hunks: []model.DiffHunk{{
			OldStart: 1,
			NewStart: 1,
			Lines:    []model.DiffLine{{Kind: model.DiffAddition, Text: "plain text"}},
		}},
	}
	if got := CheckLFSDiffLocalPresence(root, plainDiff); got != LFSLocalUnknown {
		t.Fatalf("non-pointer diff = %v, want LFSLocalUnknown", got)
	}

	// Empty target -> LFSLocalUnknown.
	if got := CheckLFSDiffLocalPresence("", pointerDiff("assets/pointer.bin")); got != LFSLocalUnknown {
		t.Fatalf("empty target = %v, want LFSLocalUnknown", got)
	}
}
