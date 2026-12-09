package lfs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const pointerVersion = "version https://git-lfs.github.com/spec/v1"
const testOID = "4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393"

func pointerText(oid, size string) string {
	return pointerVersion + "\noid sha256:" + oid + "\nsize " + size + "\n"
}

func TestParsePointer(t *testing.T) {
	t.Parallel()
	valid := pointerText(testOID, "12345")
	for _, text := range []string{valid, strings.TrimSuffix(valid, "\n"), strings.ReplaceAll(valid, "\n", "\r\n")} {
		got, ok := ParsePointer(text)
		if !ok || got != (model.LFSPointer{OID: testOID, SizeBytes: 12345}) {
			t.Errorf("parse %q = %+v, ok = %t", text, got, ok)
		}
	}
	if got, ok := ParsePointer(pointerText(testOID, "0")); !ok || got.SizeBytes != 0 {
		t.Errorf("zero-size pointer = %+v, ok = %t", got, ok)
	}
	for _, text := range []string{
		"", "plain text", "\n" + valid, valid + "\n", valid + "ordinary content", strings.Replace(valid, "/v1", "/v2", 1),
		pointerText("abc", "1"), pointerText("g"+testOID[1:], "1"), pointerText(strings.ToUpper(testOID), "1"),
		pointerText(testOID, "-1"), pointerText(testOID, "+1"), pointerText(testOID, "1.5"),
		pointerText(testOID, "9223372036854775808"),
	} {
		if _, ok := ParsePointer(text); ok {
			t.Errorf("accepted invalid pointer %q", text)
		}
	}
}

func TestParseDiffPointers(t *testing.T) {
	t.Parallel()
	toLines := func(kind model.DiffLineKind, contents string) []model.DiffLine {
		var lines []model.DiffLine
		for line := range strings.SplitSeq(strings.TrimSuffix(contents, "\n"), "\n") {
			lines = append(lines, model.DiffLine{Kind: kind, Text: line})
		}
		return lines
	}
	old := model.LFSPointer{OID: testOID, SizeBytes: 12345}
	newOID := "5" + testOID[1:]
	next := model.LFSPointer{OID: newOID, SizeBytes: 54321}
	oldLines := toLines(model.DiffDeletion, pointerText(testOID, "12345"))
	newLines := toLines(model.DiffAddition, pointerText(newOID, "54321"))

	for _, tc := range []struct {
		name  string
		lines []model.DiffLine
		old   *model.LFSPointer
		new   *model.LFSPointer
	}{
		{"modified", append([]model.DiffLine{{Kind: model.DiffContext, Text: pointerVersion}}, append(oldLines[1:], newLines[1:]...)...), &old, &next},
		{"added", newLines, nil, &next},
		{"deleted", oldLines, &old, nil},
		{"became text", slices.Concat(oldLines, toLines(model.DiffAddition, "ordinary text\n")), &old, nil},
		{"plain text", toLines(model.DiffAddition, "ordinary text\n"), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff := model.FileDiff{Hunks: []model.DiffHunk{{OldStart: 1, NewStart: 1, Lines: tc.lines}}}
			gotOld, gotNew, ok := ParseDiffPointers(diff)
			if ok != (tc.old != nil || tc.new != nil) || !equalPointers(gotOld, tc.old) || !equalPointers(gotNew, tc.new) {
				t.Fatalf("old = %v, new = %v, ok = %t", gotOld, gotNew, ok)
			}
		})
	}
	diff := model.FileDiff{Hunks: []model.DiffHunk{{OldStart: 11, NewStart: 11, Lines: newLines}}}
	if _, _, ok := ParseDiffPointers(diff); ok {
		t.Error("accepted pointer-shaped fragment in the middle of a file")
	}
	diff.Hunks[0].NewStart, diff.Truncated = 1, true
	if _, _, ok := ParseDiffPointers(diff); ok {
		t.Error("accepted truncated diff")
	}
}

func equalPointers(a, b *model.LFSPointer) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestTrackUntrackStatusAndListFiles(t *testing.T) {
	t.Parallel()
	f := newLFSFixture(t)
	ctx := t.Context()
	got, err := f.service.Status(ctx, f.repo)
	if err != nil || !got.Installed || got.Enabled || len(got.TrackedPatterns) != 0 || got.TotalFiles != 0 || got.PointerCount != 0 {
		t.Fatalf("initial status = %+v, err = %v", got, err)
	}
	f.write(".gitattributes", "# *.asset filter=lfs\n*.txt text eol=lf\n")
	if got, err := f.service.Status(ctx, f.repo); err != nil || got.Enabled {
		t.Fatalf("non-LFS attributes status = %+v, err = %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".git", "lfs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status created LFS metadata: %v", err)
	}
	f.git("lfs", "install", "--local", "--skip-smudge")
	if err := f.service.Track(ctx, f.repo, "*.bin"); err != nil {
		t.Fatal(err)
	}
	if event := f.takeEvent(); event.Type != model.EventLFSOperationCompleted || event.RepoPath != f.repo || event.Err != nil {
		t.Errorf("track event = %+v", event)
	}

	names := []string{"with spaces (large).bin", "pointer.bin"}
	data := []string{strings.Repeat("a", 12345), strings.Repeat("b", 23456)}
	for i, name := range names {
		f.write(name, data[i])
	}
	f.git("add", ".")
	f.git("commit", "-m", "track LFS objects")
	f.write(names[1], f.git("show", "HEAD:"+names[1]))
	files, err := f.service.ListTrackedFiles(ctx, f.repo)
	if err != nil || len(files) != 2 {
		t.Fatalf("files = %+v, err = %v", files, err)
	}
	for i, name := range names {
		sum := sha256.Sum256([]byte(data[i]))
		want := model.LFSFile{Path: name, OID: hex.EncodeToString(sum[:]), SizeBytes: int64(len(data[i])), Downloaded: i == 0}
		if !slices.Contains(files, want) {
			t.Errorf("files = %+v, missing %+v", files, want)
		}
	}
	got, err = f.service.Status(ctx, f.repo)
	if err != nil || !got.Installed || !got.Enabled || got.TotalFiles != 2 || got.PointerCount != 1 ||
		!slices.Equal(got.TrackedPatterns, []string{"*.bin"}) {
		t.Fatalf("tracked status = %+v, err = %v", got, err)
	}
	if _, err := f.service.Prune(ctx, f.repo, true); err != nil {
		t.Fatalf("prune dry run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".git", "lfs", "objects")); err != nil {
		t.Fatalf("prune dry run removed local objects: %v", err)
	}
	if locks, err := f.service.ListLocks(ctx, f.repo); err != nil || len(locks) != 0 {
		t.Fatalf("locks without remote = %+v, err = %v", locks, err)
	}
	if err := f.service.Untrack(ctx, f.repo, "*.bin"); err != nil {
		t.Fatal(err)
	}
	got, err = f.service.Status(ctx, f.repo)
	if err != nil || !got.Enabled || len(got.TrackedPatterns) != 0 {
		t.Fatalf("status after untrack = %+v, err = %v", got, err)
	}
}

func TestInstallIsLocalAndDetectableWithoutObjectStorage(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	f := newLFSFixture(t)
	ctx := t.Context()
	if err := f.service.Install(ctx, f.repo); err != nil {
		t.Fatal(err)
	}
	if event := f.takeEvent(); event.Type != model.EventLFSOperationCompleted || event.RepoPath != f.repo || event.Err != nil {
		t.Fatalf("install event = %+v", event)
	}
	if filter := strings.TrimSpace(f.git("config", "--local", "--get", "filter.lfs.process")); filter != "git-lfs filter-process" {
		t.Fatalf("local LFS filter = %q", filter)
	}
	if _, err := os.Stat(global); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installation touched global config: %v", err)
	}
	metadata := filepath.Join(f.repo, ".git", "lfs")
	if err := os.Rename(metadata, metadata+"-before-status"); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	got, err := f.service.Status(ctx, f.repo)
	if err != nil || !got.Installed || !got.Enabled || got.TotalFiles != 0 || got.PointerCount != 0 || len(got.TrackedPatterns) != 0 {
		t.Fatalf("installed repository without LFS storage: status %+v, error %v", got, err)
	}
}

func TestStatusUsesCommonDirInLinkedWorktrees(t *testing.T) {
	t.Parallel()
	f := newLFSFixture(t)
	f.git("commit", "--allow-empty", "-m", "initial")
	path := filepath.Join(t.TempDir(), "linked")
	f.git("worktree", "add", "-b", "linked", path)
	if err := os.MkdirAll(filepath.Join(f.repo, ".git", "lfs"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := f.service.Status(t.Context(), path)
	if err != nil || !got.Enabled || got.TotalFiles != 0 {
		t.Fatalf("linked status = %+v, err = %v", got, err)
	}
}

func TestStatusSkipsLFSCommandsForEmptyStorage(t *testing.T) {
	f := newLFSFixture(t)
	if err := os.MkdirAll(filepath.Join(f.repo, ".git", "lfs", "objects"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git-lfs"), []byte("#!/bin/sh\nexit 77\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := f.service.Status(t.Context(), f.repo)
	if err != nil || !got.Installed || !got.Enabled || got.TotalFiles != 0 || got.PointerCount != 0 || len(got.TrackedPatterns) != 0 {
		t.Fatalf("status with empty metadata = %+v, err = %v", got, err)
	}
}

func TestStatusFindsLFSAttributesWithoutAnLFSDir(t *testing.T) {
	t.Parallel()
	f := newLFSFixture(t)
	if err := os.Mkdir(filepath.Join(f.repo, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write("assets/.gitattributes", "*.png diff=lfs filter=lfs merge=lfs -text\n")
	got, err := f.service.Status(t.Context(), f.repo)
	if err != nil || !got.Enabled || !slices.Equal(got.TrackedPatterns, []string{"assets/*.png"}) {
		t.Fatalf("status from attributes = %+v, err = %v", got, err)
	}
}

func TestParseHumanReadableFileList(t *testing.T) {
	t.Parallel()
	raw := testOID + " * a file (version 2).bin (7 B)\n" +
		testOID + " - kilobytes (1.5 KB)\n" +
		testOID + " * megabytes (2.3 MB)\n" +
		testOID + " - gigabytes (3.6 GB)\n"
	files, err := parseFileList(raw)
	want := []model.LFSFile{
		{Path: "a file (version 2).bin", OID: testOID, SizeBytes: 7, Downloaded: true},
		{Path: "kilobytes", OID: testOID, SizeBytes: 1500},
		{Path: "megabytes", OID: testOID, SizeBytes: 2300000, Downloaded: true},
		{Path: "gigabytes", OID: testOID, SizeBytes: 3600000000},
	}
	if err != nil || !slices.Equal(files, want) {
		t.Fatalf("parse = %+v, err = %v", files, err)
	}
	for _, invalid := range []string{"12", "1.5 XB", "-10 B", "NaN KB", "10 EB"} {
		if _, err := parseSize(invalid); err == nil {
			t.Errorf("accepted invalid size %q", invalid)
		}
	}
}

func TestOperationsRejectInvalidInput(t *testing.T) {
	t.Parallel()
	f := newLFSFixture(t)
	ctx := t.Context()
	for _, value := range []string{"", " ", "--help", "control\x00", "newline\nattribute"} {
		if err := f.service.Track(ctx, f.repo, value); err == nil {
			t.Errorf("track accepted %q", value)
		}
		if err := f.service.Untrack(ctx, f.repo, value); err == nil {
			t.Errorf("untrack accepted %q", value)
		}
	}
	for _, path := range []string{"-", "..", "../outside", "/absolute", "safe/../../outside", ".", "  ", "invalid\x00"} {
		if _, err := f.service.Pull(ctx, f.repo, path); err == nil {
			t.Errorf("pull accepted %q", path)
		}
		if err := f.service.Lock(ctx, f.repo, path); err == nil {
			t.Errorf("lock accepted %q", path)
		}
		if err := f.service.Unlock(ctx, f.repo, path, true); err == nil {
			t.Errorf("unlock accepted %q", path)
		}
	}
	if status := f.git("status", "--porcelain"); status != "" {
		t.Fatalf("invalid input changed working tree: %s", status)
	}
}

type lfsFixture struct {
	t       *testing.T
	repo    string
	runner  *gitexec.Runner
	service *Service
	events  <-chan model.Event
}

func newLFSFixture(t *testing.T) lfsFixture {
	t.Helper()
	runner := gitexec.NewRunner(2)
	repo := t.TempDir()
	if _, err := runner.RunLFS(t.Context(), repo, "version"); errors.Is(err, exec.ErrNotFound) {
		t.Skip("git-lfs is unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	events, close := bus.Subscribe(8)
	t.Cleanup(close)
	f := lfsFixture{t, repo, runner, NewService(runner, bus), events}
	f.git("init", "--initial-branch=main", "--template=")
	f.git("config", "user.name", "Grove Test")
	f.git("config", "user.email", "grove@example.test")
	f.git("config", "commit.gpgSign", "false")
	f.git("config", "core.autocrlf", "false")
	return f
}

func (f lfsFixture) git(args ...string) string {
	f.t.Helper()
	output, err := f.runner.Run(f.t.Context(), f.repo, args...)
	if err != nil {
		f.t.Fatalf("git %q: %v (%s)", args, err, output)
	}
	return output
}

func (f lfsFixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f lfsFixture) takeEvent() model.Event {
	f.t.Helper()
	select {
	case event := <-f.events:
		return event
	default:
		f.t.Fatal("no LFS event received")
		return model.Event{}
	}
}

func TestHasLFSRuleInFileEdgeCases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		name    string
		content string
		want    bool
	}{
		{"comment", "# *.bin filter=lfs\n", false},
		{"non-lfs", "*.txt text eol=lf\n", false},
		{"prefix mismatch", "*.bin myfilter=lfs\n", false},
		{"suffix mismatch", "*.bin filter=lfs2\n", false},
		{"quoted with spaces", "\"my assets/*.bin\" diff=lfs filter=lfs\r\n", true},
		{"leading whitespace", "  *.png filter=lfs -text\n", true},
		{"end of line", "*.bin filter=lfs", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".gitattributes")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := hasLFSRuleInFile(p)
			if err != nil || got != tc.want {
				t.Fatalf("hasLFSRuleInFile(%q) = %v, %v; want %v", tc.content, got, err, tc.want)
			}
		})
	}
}
