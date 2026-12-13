package stash

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func TestStashSaveListAndRestore(t *testing.T) {
	t.Parallel()
	f := newStashFixture(t)
	ctx := t.Context()
	items, err := f.service.List(ctx, f.repo)
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("empty stash list = %+v, %v", items, err)
	}
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if items, err := f.service.List(ctx, f.repo); err != nil || len(items) != 0 {
		t.Fatalf("save without changes created a stash: %+v, %v", items, err)
	}

	f.write("code.go", "package stash\n\nconst result = 20\n")
	f.write("notes.txt", "first edit\n")
	f.write("only-local.txt", "local\n")
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{Paths: []string{"notes.txt"}}); err != nil {
		t.Fatal(err)
	}
	if status := f.git("status", "--porcelain"); status != " M code.go\n?? only-local.txt" {
		t.Fatalf("single-file stash changed other paths: %q", status)
	}
	if got := f.read("notes.txt"); got != "original\n" {
		t.Fatalf("partial stash did not restore notes.txt: %q", got)
	}
	f.write("notes.txt", "second edit\n")
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{Message: "multi", Paths: []string{"code.go", "notes.txt"}}); err != nil {
		t.Fatal(err)
	}
	if status := f.git("status", "--porcelain"); status != "?? only-local.txt" {
		t.Fatalf("multi-file stash changed other paths: %q", status)
	}
	f.write("code.go", "package stash\n\nconst result = 30\n")
	f.git("add", "--", "code.go")
	f.write("notes.txt", "third edit\n")
	message := "--full: example\x1ftext"
	out, err := f.service.Save(ctx, f.repo, SaveOptions{Message: message, IncludeUntracked: true})
	if err != nil || !strings.Contains(out, "Saved working directory") || f.git("status", "--porcelain") != "" {
		t.Fatalf("full stash = %q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "only-local.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked file remained after stash: %v", err)
	}
	items, err = f.service.List(ctx, f.repo)
	if err != nil || len(items) != 3 {
		t.Fatalf("stash list = %+v, %v", items, err)
	}
	for i, item := range items {
		wantRef := []string{"stash@{0}", "stash@{1}", "stash@{2}"}[i]
		if item.Index != i || item.Ref != wantRef || item.Branch != "main" ||
			item.Hash != f.git("rev-parse", wantRef) || item.Date.IsZero() {
			t.Fatalf("unexpected stash metadata %+v", item)
		}
	}
	if items[0].Message != message || items[1].Message != "multi" || !strings.HasSuffix(items[2].Message, "base") {
		t.Fatalf("stash messages = %+v", items)
	}
	if date, err := time.Parse(time.RFC3339, f.git("show", "-s", "--format=%aI", items[0].Hash)); err != nil ||
		!items[0].Date.Equal(date) {
		t.Fatalf("stash date = %v, want %v (%v)", items[0].Date, date, err)
	}

	files, err := f.service.GetFiles(ctx, f.repo, "stash@{2}")
	if err != nil || !slices.Equal(files, []model.FileChange{{Path: "notes.txt", Status: "M", Additions: 1, Deletions: 1}}) {
		t.Fatalf("single-file stash list = %+v, %v", files, err)
	}
	files, err = f.service.GetFiles(ctx, f.repo, "stash@{1}")
	if err != nil || len(files) != 2 || files[0].Path != "code.go" || files[1].Path != "notes.txt" {
		t.Fatalf("multi-file stash list = %+v, %v", files, err)
	}
	files, err = f.service.GetFiles(ctx, f.repo, "stash@{0}")
	if err != nil || !slices.Contains(files, model.FileChange{Path: "only-local.txt", Status: "A", Additions: 1}) ||
		len(files) != 3 {
		t.Fatalf("full stash list = %+v, %v", files, err)
	}
	if err := f.service.Apply(ctx, f.repo, "stash@{2}"); err != nil {
		t.Fatal(err)
	}
	if got := f.read("notes.txt"); got != "first edit\n" {
		t.Fatalf("apply restored %q", got)
	}
	if list, err := f.service.List(ctx, f.repo); err != nil || len(list) != 3 {
		t.Fatalf("apply changed stash list: %+v, %v", list, err)
	}
	f.git("restore", "--", "notes.txt")
	if err := f.service.Pop(ctx, f.repo, "stash@{0}"); err != nil {
		t.Fatal(err)
	}
	if f.read("only-local.txt") != "local\n" || f.read("notes.txt") != "third edit\n" ||
		!strings.Contains(f.read("code.go"), "30") {
		t.Fatal("pop did not restore tracked and untracked changes")
	}
	if list, err := f.service.List(ctx, f.repo); err != nil || len(list) != 2 || list[0].Hash != items[1].Hash {
		t.Fatalf("pop did not remove the newest stash: %+v, %v", list, err)
	}
	if err := f.service.Drop(ctx, f.repo, "stash@{1}"); err != nil {
		t.Fatal(err)
	}
	if list, err := f.service.List(ctx, f.repo); err != nil || len(list) != 1 || list[0].Hash != items[1].Hash {
		t.Fatalf("drop did not remove the selected stash: %+v, %v", list, err)
	}
}

func TestStashFileDiffUsesCommitDiffLimitsAndHighlights(t *testing.T) {
	t.Parallel()
	f := newStashFixture(t)
	ctx := t.Context()
	specialName := "nested\tname\n.txt"
	if runtime.GOOS == "windows" {
		specialName = "nested name.txt"
	}
	f.write("code.go", "package stash\n\nconst result = 42\n")
	f.write(specialName, "one line\n")
	f.write("binary.bin", "binary\x00blob")
	f.write("large.txt", strings.Repeat("large content\n", 1200))
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{IncludeUntracked: true}); err != nil {
		t.Fatal(err)
	}
	const ref = "stash@{0}"
	files, err := f.service.GetFiles(ctx, f.repo, ref)
	if err != nil || !slices.Contains(files, model.FileChange{Path: "binary.bin", Status: "A", IsBinary: true}) ||
		!slices.Contains(files, model.FileChange{Path: specialName, Status: "A", Additions: 1}) {
		t.Fatalf("stash file metadata = %+v, %v", files, err)
	}
	cfg := config.Default()
	cfg.Diff.MaxFileBytes = 512
	cfg.Diff.MaxFileLines = 512
	svc := NewService(f.runner, cfg, highlight.NewDefault())
	patch, err := svc.GetFileDiff(ctx, f.repo, ref, "code.go", diff.DiffOptions{Highlight: true, ContextLines: 1})
	if err != nil || patch.Status != "M" || !strings.Contains(patch.Raw, "+const result = 42") || len(patch.Hunks) != 1 ||
		!slices.ContainsFunc(patch.Hunks[0].Lines, func(line model.DiffLine) bool {
			return line.Kind == model.DiffAddition && len(line.Tokens) > 0
		}) {
		t.Fatalf("highlighted tracked patch = %+v, %v", patch, err)
	}
	patch, err = svc.GetFileDiff(ctx, f.repo, ref, specialName, diff.DiffOptions{})
	if err != nil || patch.Status != "A" || !strings.Contains(patch.Raw, "+one line") {
		t.Fatalf("untracked patch = %+v, %v", patch, err)
	}
	patch, err = svc.GetFileDiff(ctx, f.repo, ref, "binary.bin", diff.DiffOptions{})
	if err != nil || !patch.IsBinary || patch.Raw != "" {
		t.Fatalf("binary patch = %+v, %v", patch, err)
	}
	patch, err = svc.GetFileDiff(ctx, f.repo, ref, "large.txt", diff.DiffOptions{})
	if err != nil || !patch.TooLarge || !patch.Truncated || patch.Raw != "" ||
		patch.FileBytes <= cfg.Diff.MaxFileBytes || patch.TotalLines <= cfg.Diff.MaxFileLines {
		t.Fatalf("collapsed patch = %+v, %v", patch, err)
	}
	forced, err := svc.GetFileDiff(ctx, f.repo, ref, "large.txt", diff.DiffOptions{Force: true})
	if err != nil || forced.TooLarge || forced.FileBytes != patch.FileBytes || !strings.Contains(forced.Raw, "+large content") {
		t.Fatalf("force load = %d bytes, too large %v, %v", forced.FileBytes, forced.TooLarge, err)
	}
	var previews []string
	previewDiff, err := svc.GetFileDiff(ctx, f.repo, ref, specialName, diff.DiffOptions{
		Highlight: true,
		PublishPreview: func(d model.FileDiff) {
			previews = append(previews, d.Status)
		},
	})
	if err != nil || previewDiff.Status != "A" || len(previews) > 1 {
		t.Fatalf("untracked preview diff = %+v, previews = %v, err = %v", previewDiff, previews, err)
	}
}

func TestStashSaveUsesLiteralPaths(t *testing.T) {
	t.Parallel()
	f := newStashFixture(t)
	f.write("[notes].txt", "literal path\n")
	f.write("notes.txt", "leave in worktree\n")
	if _, err := f.service.Save(t.Context(), f.repo, SaveOptions{IncludeUntracked: true, Paths: []string{"[notes].txt"}}); err != nil {
		t.Fatal(err)
	}
	files, err := f.service.GetFiles(t.Context(), f.repo, "stash@{0}")
	if err != nil || len(files) != 1 || files[0].Path != "[notes].txt" || f.read("notes.txt") != "leave in worktree\n" {
		t.Fatalf("literal path stash = %+v, %v", files, err)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "[notes].txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("selected untracked file remained in the worktree: %v", err)
	}
}

func TestStashPopConflictKeepsEntry(t *testing.T) {
	t.Parallel()
	f := newStashFixture(t)
	ctx := t.Context()
	f.write("notes.txt", "stashed version\n")
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	f.write("notes.txt", "conflicting version\n")
	f.git("commit", "-am", "conflicting version")
	if err := f.service.Pop(ctx, f.repo, "stash@{0}"); err == nil {
		t.Fatal("conflicting pop unexpectedly succeeded")
	}
	if items, err := f.service.List(ctx, f.repo); err != nil || len(items) != 1 ||
		f.git("diff", "--name-only", "--diff-filter=U") != "notes.txt" {
		t.Fatalf("conflicting pop did not preserve the stash and conflict: %+v, %v", items, err)
	}
}

func TestStashRejectsInvalidInputs(t *testing.T) {
	t.Parallel()
	f := newStashFixture(t)
	ctx := t.Context()
	f.write("notes.txt", "stashed\n")
	if _, err := f.service.Save(ctx, f.repo, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	f.write("notes.txt", "keep\n")
	original := f.git("rev-parse", "refs/stash")
	for _, path := range []string{"", ".", "..", "-u", "./--all", "../notes.txt", "nested/../notes.txt", "/notes.txt", ".git/config", "bad\x00path"} {
		if _, err := f.service.Save(ctx, f.repo, SaveOptions{Paths: []string{"notes.txt", path}}); err == nil {
			t.Errorf("Save accepted invalid path %q", path)
		}
	}
	for _, ref := range []string{"", "--all", "HEAD", "refs/stash", "stash", "stash@{-1}", "stash@{+0}", "stash@{}", "stash@{0}^1", "stash@{123456789}", "stash@{99999999999999999999999}"} {
		for _, op := range []func(context.Context, string, string) error{f.service.Apply, f.service.Pop, f.service.Drop} {
			if err := op(ctx, f.repo, ref); err == nil || !strings.Contains(err.Error(), "invalid Git stash ref") {
				t.Errorf("stash mutation with ref %q = %v", ref, err)
			}
		}
		if _, err := f.service.GetFiles(ctx, f.repo, ref); err == nil || !strings.Contains(err.Error(), "invalid Git stash ref") {
			t.Errorf("GetFiles with ref %q = %v", ref, err)
		}
		if _, err := f.service.GetFileDiff(ctx, f.repo, ref, "notes.txt", diff.DiffOptions{}); err == nil ||
			!strings.Contains(err.Error(), "invalid Git stash ref") {
			t.Errorf("GetFileDiff with ref %q = %v", ref, err)
		}
	}
	if _, err := f.service.GetFiles(ctx, f.repo, "stash@{12}"); err == nil {
		t.Error("GetFiles accepted a nonexistent stash entry")
	}
	if _, err := f.service.GetFileDiff(ctx, f.repo, "stash@{0}", "../notes.txt", diff.DiffOptions{}); err == nil {
		t.Error("GetFileDiff accepted traversal")
	}
	if f.git("rev-parse", "refs/stash") != original || f.read("notes.txt") != "keep\n" {
		t.Fatal("invalid inputs changed stash or worktree")
	}
}

type stashFixture struct {
	t       *testing.T
	repo    string
	runner  *gitexec.Runner
	service *Service
}

func newStashFixture(t *testing.T) stashFixture {
	t.Helper()
	repo := t.TempDir()
	runner := gitexec.NewRunner(2)
	// Register after t.TempDir so LIFO cleanup closes pooled git processes
	// before Windows removes the temp repo directory.
	t.Cleanup(runner.Close)
	f := stashFixture{t: t, repo: repo, runner: runner, service: NewService(runner, nil, nil)}
	f.git("init", "--initial-branch=main", "--template=")
	f.git("config", "user.name", "Grove Test")
	f.git("config", "user.email", "grove@example.test")
	f.git("config", "commit.gpgSign", "false")
	f.git("config", "core.autocrlf", "false")
	f.git("config", "core.autocrlf", "false")
	f.write("code.go", "package stash\n\nconst result = 10\n")
	f.write("notes.txt", "original\n")
	f.git("add", "--", "code.go", "notes.txt")
	f.git("commit", "-m", "base")
	return f
}

func (f stashFixture) git(args ...string) string {
	f.t.Helper()
	out, err := f.runner.Run(f.t.Context(), f.repo, args...)
	if err != nil {
		f.t.Fatalf("git %q: %v (%s)", args, err, out)
	}
	return strings.TrimSuffix(out, "\n")
}

func (f stashFixture) write(path, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, path), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f stashFixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.repo, path))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestNewServiceWithDiff(t *testing.T) {
	t.Parallel()
	runner := gitexec.NewRunner(1)
	t.Cleanup(runner.Close)
	shared := diff.NewService(runner, nil, nil)
	if svc := NewServiceWithDiff(runner, shared); svc.diffs != shared {
		t.Fatal("NewServiceWithDiff did not retain provided diff.Service")
	}
	if svc := NewServiceWithDiff(runner, nil); svc.diffs == nil {
		t.Fatal("NewServiceWithDiff(runner, nil) left diffs nil")
	}
}
