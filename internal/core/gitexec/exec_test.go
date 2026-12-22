package gitexec

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/core/model"
)

func TestRunnerOutputAndGitError(t *testing.T) {
	repo, git := newTestRepo(t)
	runner := NewRunner(2)
	payload := []byte(" spaces  \r\n\x00\xff")
	hash, err := runner.RunWithStdin(t.Context(), repo, payload, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := runner.RunBytes(t.Context(), repo, "cat-file", "blob", strings.TrimSpace(hash))
	if err != nil || !bytes.Equal(blob, payload) {
		t.Fatalf("blob = %q, err = %v", blob, err)
	}

	git("commit", "--allow-empty", "-m", "base")
	output := git("log", "-1", "--format=%s")
	lines, err := runner.RunLines(t.Context(), repo, "log", "-1", "--format=%s%n")
	if output != "base\n" || err != nil || !slices.Equal(lines, []string{"base", ""}) {
		t.Fatalf("stdout = %q, lines = %q, err = %v", output, lines, err)
	}
	args := []string{"rev-parse", "--verify", "refs/heads/missing"}
	_, err = runner.Run(t.Context(), repo, args...)
	var gitErr *GitError
	if !errors.As(err, &gitErr) || gitErr.Dir != repo || gitErr.ExitCode <= 0 ||
		!slices.Equal(gitErr.Cmd, append([]string{"git"}, args...)) || gitErr.Stderr == "" {
		t.Fatalf("unexpected error: %#v", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("GitError did not preserve the exit error: %v", err)
	}

	// Stdout-only failure (e.g. git commit with nothing staged) should populate GitError.Stdout and Error().
	_, err = runner.Run(t.Context(), repo, "commit", "-m", "empty")
	var commitErr *GitError
	if !errors.As(err, &commitErr) || !strings.Contains(commitErr.Stdout, "nothing to commit") || !strings.Contains(commitErr.Error(), "nothing to commit") {
		t.Fatalf("stdout-only commit error = %#v, err = %v", commitErr, err)
	}
	if got := capGitErrorOutput([]byte("bin\x00data")); got != "" {
		t.Fatalf("binary stdout should be omitted, got %q", got)
	}
	if got := capGitErrorOutput(bytes.Repeat([]byte("a"), maxGitErrorStdout+64)); !strings.HasSuffix(got, "…(truncated)") {
		t.Fatalf("oversized stdout should truncate, got len=%d", len(got))
	}
}

func TestRunnerAugmentsFinderPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Finder PATH test runs on macOS")
	}
	t.Setenv("PATH", "")
	runner := NewRunner(1)
	version, err := runner.Run(t.Context(), t.TempDir(), "--version")
	if err != nil || !strings.HasPrefix(version, "git version ") {
		t.Fatalf("git version = %q, err = %v", version, err)
	}
	gotPath, err := runner.Run(t.Context(), t.TempDir(), "-c", "alias.grove-path=!printf '%s' \"$PATH\"", "grove-path")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range fallbackPath {
		if !slices.Contains(filepath.SplitList(gotPath), dir) {
			t.Errorf("PATH %q lacks %q", gotPath, dir)
		}
	}
	if _, err := lookPath("git-lfs", augmentedPath("")); err != nil {
		t.Skip("git-lfs is unavailable")
	}
	version, err = runner.RunLFS(t.Context(), t.TempDir(), "version")
	if err != nil || !strings.HasPrefix(version, "git-lfs/") {
		t.Fatalf("git-lfs version = %q, err = %v", version, err)
	}
}

func TestRunnerUsesExplicitRepositoryDespiteInheritedGitContext(t *testing.T) {
	repo, git := newTestRepo(t)
	other, otherGit := newTestRepo(t)
	git("commit", "--allow-empty", "-m", "selected")
	otherGit("commit", "--allow-empty", "-m", "inherited")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	output, err := NewRunner(1).Run(t.Context(), repo, "log", "-1", "--format=%s")
	if err != nil || output != "selected\n" {
		t.Fatalf("explicit repository returned %q, %v", output, err)
	}
}

func TestRunnerCancellationAndConcurrency(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Git executable requires a POSIX shell")
	}
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	script := "#!/bin/sh\nif [ \"$1\" = hold ]; then\n  : > \"$2\"\n  exec sleep 30\nfi\nprintf 'ran\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	runner := NewRunner(1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	active := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, bin, "hold", started)
		active <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first subprocess did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	queued, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if output, err := runner.Run(queued, bin, "probe"); !errors.Is(err, context.DeadlineExceeded) || output != "" {
		t.Fatalf("queued command ran before slot was free: %q, %v", output, err)
	}
	cancel()
	select {
	case err := <-active:
		var gitErr *GitError
		if !errors.Is(err, context.Canceled) || !errors.As(err, &gitErr) {
			t.Fatalf("running command returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("running command did not stop")
	}
	next, stopNext := context.WithTimeout(t.Context(), 3*time.Second)
	defer stopNext()
	if output, err := runner.Run(next, bin, "probe"); err != nil || output != "ran\n" {
		t.Fatalf("semaphore slot was not reusable: %q, %v", output, err)
	}
}

func TestParseStatusPorcelainV2RealRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses filenames with tabs and newlines")
	}
	repo, git := newTestRepo(t)
	readStatus := func(args ...string) Status {
		t.Helper()
		output := git(append([]string{"-c", "core.quotePath=true", "status", "--porcelain=v2", "--branch"}, args...)...)
		status, err := ParseStatusPorcelainV2([]byte(output))
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if got := readStatus("-z"); !reflect.DeepEqual(got, Status{Branch: "main"}) {
		t.Fatalf("unborn repo status = %+v", got)
	}

	oldPath, newPath := "旧\tname.txt", "新\n name.txt"
	writeTestFile(t, repo, oldPath, "rename me\n")
	writeTestFile(t, repo, "both.txt", "base\n")
	writeTestFile(t, repo, "deleted.txt", "delete me\n")
	git("add", "--", ".")
	git("commit", "-m", "base")
	git("switch", "-c", "upstream")
	git("commit", "--allow-empty", "-m", "upstream")
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "local")
	git("branch", "--set-upstream-to=upstream", "main")
	head := strings.TrimSpace(git("rev-parse", "HEAD"))

	git("mv", "--", oldPath, newPath)
	writeTestFile(t, repo, newPath, "edited after rename\n")
	writeTestFile(t, repo, "both.txt", "index\n")
	git("add", "--", "both.txt")
	writeTestFile(t, repo, "both.txt", "worktree\n")
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, repo, " untracked \"quote\" ", "untracked\n")

	want := Status{
		Branch: "main", HeadSHA: head, Upstream: "upstream", Ahead: 1, Behind: 1,
		StagedCount: 2, UnstagedCount: 3, UntrackedCount: 1,
		Changes: []model.FileChange{
			{Path: "both.txt", Status: "M", Staged: true},
			{Path: "both.txt", Status: "M"},
			{Path: "deleted.txt", Status: "D"},
			{Path: newPath, OldPath: oldPath, Status: "R", Staged: true},
			{Path: newPath, Status: "M"},
			{Path: " untracked \"quote\" ", Status: "?"},
		},
	}
	for _, args := range [][]string{nil, {"-z"}} {
		got := readStatus(args...)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("status %v = %+v, want %+v", args, got, want)
		}
	}
	git("switch", "--detach")
	detached := readStatus("-z")
	if !detached.Detached || detached.Branch != "" || detached.HeadSHA != head || detached.Upstream != "" {
		t.Fatalf("detached status = %+v", detached)
	}
}

func TestParseStatusPorcelainV2Conflict(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "conflict.txt", "base\n")
	git("add", "--", "conflict.txt")
	git("commit", "-m", "base")
	git("switch", "-c", "other")
	writeTestFile(t, repo, "conflict.txt", "other\n")
	git("commit", "-am", "other")
	git("switch", "main")
	writeTestFile(t, repo, "conflict.txt", "main\n")
	git("commit", "-am", "main")
	runner := NewRunner(1)
	if _, err := runner.Run(t.Context(), repo, "merge", "other"); err == nil {
		t.Fatal("expected a merge conflict")
	}
	got, err := ParseStatusPorcelainV2([]byte(git("status", "--porcelain=v2", "--branch", "-z")))
	want := []model.FileChange{{Path: "conflict.txt", Status: "U", ConflictCode: "UU"}}
	if err != nil || got.StagedCount != 0 || got.UnstagedCount != 1 || !slices.Equal(got.Changes, want) {
		t.Fatalf("conflict status = %+v, err = %v", got, err)
	}
}

func TestParseStatusPorcelainV2InvalidOutput(t *testing.T) {
	for _, input := range []string{
		"# branch.ab x1 -1\n",
		"1 M. N...\n",
		"2 R. N... 100644 100644 100644 abc abc R100 new\x00",
		"? \"unterminated\n",
		"? \n",
	} {
		if _, err := ParseStatusPorcelainV2([]byte(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
	got, err := ParseStatusPorcelainV2([]byte("# unknown field\n# branch.ab +? -?\n! ignored.txt\n"))
	if err != nil || !reflect.DeepEqual(got, Status{}) {
		t.Fatalf("unknown header or ignored path changed status: %+v, %v", got, err)
	}
}

func newTestRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	runner := NewRunner(2)
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git("init", "--initial-branch=main")
	git("config", "user.name", "Grove Test")
	git("config", "user.email", "grove@example.invalid")
	git("config", "status.renames", "true")
	return dir, git
}

func writeTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerBoundsBlobStdout(t *testing.T) {
	repo, _ := newTestRepo(t)
	runner := NewRunner(1)
	payload := bytes.Repeat([]byte{'x'}, 64<<10)
	hash, err := runner.RunWithStdin(t.Context(), repo, payload, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"cat-file", "blob", strings.TrimSpace(hash)}
	got, err := runner.RunBytesLimited(t.Context(), repo, int64(len(payload)), args...)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("exact limit read %d bytes: %v", len(got), err)
	}
	got, err = runner.RunBytesLimited(t.Context(), repo, int64(len(payload)-1), args...)
	if err == nil || len(got) != 0 {
		t.Fatalf("over the limit read %d bytes: %v", len(got), err)
	}
}

func TestRunnerRunToAndPathCacheInvalidation(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "a.txt", "a\n")
	writeTestFile(t, repo, "b.txt", "b\n")
	git("add", "--", ".")
	runner := NewRunner(2)

	want, err := runner.RunBytes(t.Context(), repo, "ls-files", "--cached", "-z")
	if err != nil {
		t.Fatal(err)
	}
	var streamed bytes.Buffer
	if err := runner.RunTo(t.Context(), repo, &streamed, "ls-files", "--cached", "-z"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(streamed.Bytes(), want) {
		t.Fatalf("RunTo = %q, want %q", streamed.Bytes(), want)
	}
	var errOut bytes.Buffer
	err = runner.RunTo(t.Context(), repo, &errOut, "rev-parse", "--verify", "refs/heads/missing")
	var gitErr *GitError
	if !errors.As(err, &gitErr) || gitErr.ExitCode <= 0 {
		t.Fatalf("RunTo error = %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf 'override\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := runner.Run(t.Context(), repo, "--version")
	if err != nil || out != "override\n" {
		t.Fatalf("PATH cache did not invalidate: out = %q, err = %v", out, err)
	}
}

func TestRunnerPriorityForegroundPreemptsBackground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Git executable requires a POSIX shell")
	}
	if IsBackground(nil) || IsBackground(t.Context()) || !IsBackground(WithBackground(t.Context())) || !IsBackground(WithBackground(nil)) {
		t.Fatal("background context helpers returned unexpected values")
	}
	for _, tc := range []struct{ maxTotal, wantBG int }{
		{1, 1}, {2, 1}, {3, 1}, {4, 2}, {6, 4}, {8, 6}, {9, 6}, {12, 8},
	} {
		if got := newPrioritySem(tc.maxTotal).maxBG; got != tc.wantBG {
			t.Errorf("maxBG(%d) = %d, want %d", tc.maxTotal, got, tc.wantBG)
		}
	}

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  hold) : > \"$2\"; exec sleep 30 ;;\n" +
		"  mark) printf '%s\\n' \"$2\" >> \"$3\"; printf '%s\\n' \"$2\" ;;\n" +
		"  *) printf 'ran\\n' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	waitFile := func(path string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(path); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", path)
	}

	// Part 1: Background saturates bgLimit=2 on a 4-slot runner, while foreground runs immediately.
	runner := NewRunner(4)
	defer runner.Close()
	bgCtx, cancelBG := context.WithCancel(WithBackground(t.Context()))
	defer cancelBG()

	var bgWG sync.WaitGroup
	for _, name := range []string{"bg1", "bg2"} {
		started := filepath.Join(bin, name)
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			if _, err := runner.Run(bgCtx, bin, "hold", started); err != nil && bgCtx.Err() == nil {
				t.Errorf("background hold %s failed unexpectedly: %v", name, err)
			}
		}()
		waitFile(started)
	}

	// 3rd background request must wait (and cancel cleanly without leaking slots).
	queuedBG, stopQueuedBG := context.WithTimeout(WithBackground(t.Context()), 60*time.Millisecond)
	defer stopQueuedBG()
	if out, err := runner.Run(queuedBG, bin, "probe"); !errors.Is(err, context.DeadlineExceeded) || out != "" {
		t.Fatalf("3rd background command bypassed bgLimit: out=%q, err=%v", out, err)
	}

	// Foreground requests must execute immediately despite saturated background slots.
	var fgWG sync.WaitGroup
	for range 2 {
		fgWG.Add(1)
		go func() {
			defer fgWG.Done()
			fgCtx, stopFG := context.WithTimeout(t.Context(), 10*time.Second)
			defer stopFG()
			out, err := runner.Run(fgCtx, bin, "probe")
			if err != nil || out != "ran\n" {
				t.Errorf("foreground probe failed while bg saturated: out=%q, err=%v", out, err)
			}
		}()
	}
	fgWG.Wait()

	cancelBG()
	bgWG.Wait()

	// Part 2: When all slots are full (maxConcurrent=1), queued foreground wakes ahead of queued background.
	single := NewRunner(1)
	defer single.Close()
	holdCtx, cancelHold := context.WithCancel(t.Context())
	defer cancelHold()
	holdMarker := filepath.Join(bin, "single-hold")
	orderFile := filepath.Join(bin, "order.txt")
	holdDone := make(chan struct{})
	go func() {
		defer close(holdDone)
		if _, err := single.Run(holdCtx, bin, "hold", holdMarker); err != nil && holdCtx.Err() == nil {
			t.Errorf("single hold failed unexpectedly: %v", err)
		}
	}()
	waitFile(holdMarker)

	waitQueued := func(wantFG, wantBG int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			single.sem.mu.Lock()
			fgN, bgN := len(single.sem.fgWait), len(single.sem.bgWait)
			single.sem.mu.Unlock()
			if fgN == wantFG && bgN == wantBG {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for queues fg=%d bg=%d", wantFG, wantBG)
	}

	var orderWG sync.WaitGroup
	orderWG.Add(2)
	go func() {
		defer orderWG.Done()
		if _, err := single.Run(WithBackground(t.Context()), bin, "mark", "bg", orderFile); err != nil {
			t.Errorf("queued bg failed: %v", err)
		}
	}()
	waitQueued(0, 1)
	go func() {
		defer orderWG.Done()
		if _, err := single.Run(t.Context(), bin, "mark", "fg", orderFile); err != nil {
			t.Errorf("queued fg failed: %v", err)
		}
	}()
	waitQueued(1, 1)

	cancelHold()
	<-holdDone
	orderWG.Wait()

	rawOrder, err := os.ReadFile(orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(rawOrder)); got != "fg\nbg" {
		t.Fatalf("wake order = %q, want %q", got, "fg\nbg")
	}
}

func TestRunnerRunBytesWithStdin(t *testing.T) {
	repo, _ := newTestRepo(t)
	runner := NewRunner(2)
	defer runner.Close()
	payload := []byte("bin\x00\xff\r\npayload")
	hash, err := runner.RunBytesWithStdin(t.Context(), repo, payload, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	oid := strings.TrimSpace(string(hash))
	out, err := runner.RunBytesWithStdin(t.Context(), repo, []byte(oid+"\n"), "cat-file", "--batch")
	if err != nil || !bytes.Contains(out, payload) {
		t.Fatalf("RunBytesWithStdin cat-file = %q, err = %v", out, err)
	}
}

func TestBuildGitEnvCaseInsensitivePATH(t *testing.T) {
	cmd := exec.Command("git")
	cmd.Env = []string{
		"HOME=/tmp/home",
		"Path=/old/path",
		"GIT_DIR=/tmp/repo/.git",
		"git_work_tree=/tmp/repo",
	}
	buildGitEnv(cmd, "/tmp/target", "/new/path")
	pathEntries := 0
	for _, entry := range cmd.Env {
		key, val, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "PATH") {
			pathEntries++
			if val != "/new/path" {
				t.Fatalf("PATH entry = %q, want value /new/path", entry)
			}
		}
		if strings.EqualFold(key, "GIT_DIR") || strings.EqualFold(key, "GIT_WORK_TREE") {
			t.Fatalf("local git env was not stripped: %q", entry)
		}
	}
	if pathEntries != 1 {
		t.Fatalf("expected 1 PATH entry, got %d in %v", pathEntries, cmd.Env)
	}
}
