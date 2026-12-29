//go:build unix

package gitexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestConfigureCommandSkipsNonContextAndGuardsProcess(t *testing.T) {
	plain := exec.Command("/bin/true")
	configureCommand(plain)
	if plain.Cancel != nil {
		t.Fatal("configureCommand must not set Cancel when cmd.Cancel is nil")
	}
	if plain.SysProcAttr != nil {
		t.Fatalf("configureCommand must leave SysProcAttr nil when cmd.Cancel is nil, got %+v", plain.SysProcAttr)
	}

	existing := &syscall.SysProcAttr{}
	ctxCmd := exec.CommandContext(t.Context(), "/bin/true")
	ctxCmd.SysProcAttr = existing
	configureCommand(ctxCmd)
	if ctxCmd.SysProcAttr != existing {
		t.Fatal("configureCommand replaced existing SysProcAttr instead of preserving it")
	}
	if !ctxCmd.SysProcAttr.Setpgid || ctxCmd.SysProcAttr.Pgid != 0 {
		t.Fatalf("unexpected SysProcAttr: %+v", ctxCmd.SysProcAttr)
	}
	if err := ctxCmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Cancel with nil Process = %v, want os.ErrProcessDone", err)
	}
	ctxCmd.Process = &os.Process{Pid: 1}
	if err := ctxCmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Cancel with Pid=1 = %v, want os.ErrProcessDone", err)
	}
	ctxCmd.Process = &os.Process{Pid: 0}
	if err := ctxCmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Cancel with Pid=0 = %v, want os.ErrProcessDone", err)
	}
}

func writeFakeGrandchildGit(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "fake-git")
	// Modes:
	//   ok -> print "ok\n" and exit 0
	//   --version -> print "git version 2.99.0-proc-test\n"
	//   grandchild <ready> <parentInfo> <childInfo> <lateMarker>
	//     writes parent "pid pgid", spawns a SIGTERM-ignoring grandchild holding
	//     stdout/stderr open that writes child "pid pgid", signals <ready>, sleeps,
	//     and if not killed writes <lateMarker>.
	//   askpass -> invokes $GIT_ASKPASS and prints the response.
	script := `#!/bin/sh
set -eu
case "${1:-}" in
  ok)
    printf 'ok\n'
    exit 0
    ;;
  --version)
    if [ -n "${GROVE_SLOW_VERSION_READY:-}" ]; then
      (
        trap '' TERM
        child_pgid=$(ps -o pgid= -p $$ | tr -d ' ')
        printf '%s %s\n' "$$" "$child_pgid" > "${GROVE_SLOW_VERSION_CHILD}.tmp"
        mv "${GROVE_SLOW_VERSION_CHILD}.tmp" "${GROVE_SLOW_VERSION_CHILD}"
        : > "${GROVE_SLOW_VERSION_READY}"
        sleep 30
        : > "${GROVE_SLOW_VERSION_LATE}"
      ) &
      wait
      exit 0
    fi
    printf 'git version 2.99.0-proc-test\n'
    exit 0
    ;;
  askpass)
    printf 'GIT_ASKPASS=%s\nGROVE_ASKPASS_MODE=%s\nGROVE_ASKPASS_ADDR=%s\nGROVE_ASKPASS_TOKEN=%s\n' \
      "${GIT_ASKPASS:-}" "${GROVE_ASKPASS_MODE:-}" "${GROVE_ASKPASS_ADDR:-}" "${GROVE_ASKPASS_TOKEN:-}"
    "$GIT_ASKPASS" "Password for 'https://example.invalid': "
    exit 0
    ;;
  grandchild)
    ready="$2"
    parent_info="$3"
    child_info="$4"
    late_marker="$5"
    parent_pgid=$(ps -o pgid= -p $$ | tr -d ' ')
    printf '%s %s\n' "$$" "$parent_pgid" > "${parent_info}.tmp"
    mv "${parent_info}.tmp" "${parent_info}"
    (
      trap '' TERM
      child_pgid=$(ps -o pgid= -p $$ | tr -d ' ')
      printf '%s %s\n' "$$" "$child_pgid" > "${child_info}.tmp"
      mv "${child_info}.tmp" "${child_info}"
      : > "${ready}"
      sleep 30
      : > "${late_marker}"
    ) &
    wait
    exit 0
    ;;
  *)
    printf 'unexpected arg: %s\n' "${1:-}" >&2
    exit 2
    ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func readPIDAndPGID(t *testing.T, path string) (int, int) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 2 {
		t.Fatalf("unexpected pid/pgid payload %q in %s", string(raw), path)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		t.Fatalf("parse pid %q: %v", fields[0], err)
	}
	pgid, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("parse pgid %q: %v", fields[1], err)
	}
	return pid, pgid
}

func TestUnixProcessGroupCancelTimeoutAndSemaphoreReuse(t *testing.T) {
	fakeGit := writeFakeGrandchildGit(t)
	runner := NewRunnerWithOptions(1, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: fakeGit,
	})
	t.Cleanup(runner.Close)
	workDir := t.TempDir()
	testPGID := syscall.Getpgrp()

	t.Run("CancelKillsSIGTERM-IgnoringGrandchild", func(t *testing.T) {
		dir := t.TempDir()
		ready := filepath.Join(dir, "ready")
		parentInfo := filepath.Join(dir, "parent")
		childInfo := filepath.Join(dir, "child")
		lateMarker := filepath.Join(dir, "late")

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		done := make(chan error, 1)
		go func() {
			_, err := runner.Run(ctx, workDir, "grandchild", ready, parentInfo, childInfo, lateMarker)
			done <- err
		}()

		waitForFile(t, ready, 3*time.Second)
		parentPID, parentPGID := readPIDAndPGID(t, parentInfo)
		childPID, childPGID := readPIDAndPGID(t, childInfo)
		t.Cleanup(func() {
			killProcessForTest(-parentPGID)
			killProcessForTest(childPID)
		})

		if parentPGID != parentPID {
			t.Fatalf("parent pgid = %d, want parent pid %d", parentPGID, parentPID)
		}
		if parentPGID == testPGID {
			t.Fatalf("parent pgid %d was not isolated from test pgid %d", parentPGID, testPGID)
		}
		if childPGID != parentPGID {
			t.Fatalf("grandchild pgid = %d, want parent pgid %d", childPGID, parentPGID)
		}

		cancel()

		select {
		case err := <-done:
			var gitErr *GitError
			if !errors.Is(err, context.Canceled) || !errors.As(err, &gitErr) {
				t.Fatalf("cancelled Run returned %v, want *GitError wrapping context.Canceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled Run hung waiting on grandchild holding pipes")
		}

		waitProcessGone(t, childPID)
		time.Sleep(50 * time.Millisecond)
		if _, err := os.Stat(lateMarker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("grandchild wrote late marker after cancel: err=%v", err)
		}

		out, err := runner.Run(t.Context(), workDir, "ok")
		if err != nil || out != "ok\n" {
			t.Fatalf("semaphore slot reuse after cancel = (%q, %v), want (\"ok\\n\", nil)", out, err)
		}
	})

	t.Run("DeadlineTimeoutKillsGrandchild", func(t *testing.T) {
		dir := t.TempDir()
		ready := filepath.Join(dir, "ready")
		parentInfo := filepath.Join(dir, "parent")
		childInfo := filepath.Join(dir, "child")
		lateMarker := filepath.Join(dir, "late")

		ctx, cancel := context.WithTimeout(t.Context(), 350*time.Millisecond)
		defer cancel()

		done := make(chan error, 1)
		go func() {
			_, err := runner.Run(ctx, workDir, "grandchild", ready, parentInfo, childInfo, lateMarker)
			done <- err
		}()

		waitForFile(t, ready, 3*time.Second)
		_, parentPGID := readPIDAndPGID(t, parentInfo)
		childPID, childPGID := readPIDAndPGID(t, childInfo)
		t.Cleanup(func() {
			killProcessForTest(-parentPGID)
			killProcessForTest(childPID)
		})
		if childPGID != parentPGID {
			t.Fatalf("grandchild pgid = %d, want parent pgid %d", childPGID, parentPGID)
		}

		select {
		case err := <-done:
			var gitErr *GitError
			if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &gitErr) {
				t.Fatalf("timed-out Run returned %v, want *GitError wrapping context.DeadlineExceeded", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed-out Run hung waiting on grandchild")
		}

		waitProcessGone(t, childPID)
		time.Sleep(50 * time.Millisecond)
		if _, err := os.Stat(lateMarker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("grandchild wrote late marker after timeout: err=%v", err)
		}

		out, err := runner.Run(t.Context(), workDir, "ok")
		if err != nil || out != "ok\n" {
			t.Fatalf("semaphore slot reuse after timeout = (%q, %v), want (\"ok\\n\", nil)", out, err)
		}
	})

	t.Run("NormalExitNoRace", func(t *testing.T) {
		concRunner := NewRunnerWithOptions(4, RunnerOptions{
			GitSource:     gitSourceCustom,
			CustomGitPath: fakeGit,
		})
		t.Cleanup(concRunner.Close)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				out, err := concRunner.Run(ctx, workDir, "ok")
				if err != nil || out != "ok\n" {
					t.Errorf("normal Run = (%q, %v), want (\"ok\\n\", nil)", out, err)
				}
			}()
		}
		wg.Wait()
	})
}

func TestUnixProcessGroupPreservesProbeVersionCatFileAndAskPass(t *testing.T) {
	fakeGit := writeFakeGrandchildGit(t)

	t.Run("ProbeVersionNormalAndCancel", func(t *testing.T) {
		tc := ResolveToolchain(t.Context(), RunnerOptions{
			GitSource:     gitSourceCustom,
			CustomGitPath: fakeGit,
		})
		if tc.Err != nil || tc.GitVersion != "git version 2.99.0-proc-test" {
			t.Fatalf("ResolveToolchain = %+v", tc)
		}

		dir := t.TempDir()
		ready := filepath.Join(dir, "ready")
		childInfo := filepath.Join(dir, "child")
		lateMarker := filepath.Join(dir, "late")
		t.Setenv("GROVE_SLOW_VERSION_READY", ready)
		t.Setenv("GROVE_SLOW_VERSION_CHILD", childInfo)
		t.Setenv("GROVE_SLOW_VERSION_LATE", lateMarker)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := probeVersion(ctx, fakeGit, augmentedPath(os.Getenv("PATH")), "--version")
			done <- err
		}()
		waitForFile(t, ready, 3*time.Second)
		childPID, childPGID := readPIDAndPGID(t, childInfo)
		t.Cleanup(func() {
			killProcessForTest(-childPGID)
			killProcessForTest(childPID)
		})
		cancel()

		select {
		case err := <-done:
			if err == nil {
				t.Fatal("cancelled probeVersion unexpectedly succeeded")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled probeVersion hung waiting on grandchild")
		}
		waitProcessGone(t, childPID)
		time.Sleep(50 * time.Millisecond)
		if _, err := os.Stat(lateMarker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("probeVersion grandchild wrote late marker: err=%v", err)
		}
	})

	t.Run("CatFilePreserved", func(t *testing.T) {
		repo, git := newTestRepo(t)
		writeTestFile(t, repo, "hello.txt", "world\n")
		git("add", "hello.txt")
		git("commit", "-m", "add hello")

		runner := NewRunner(2)
		t.Cleanup(runner.Close)
		metas, err := runner.CatFileBatchCheck(t.Context(), repo, []string{"HEAD:hello.txt"})
		if err != nil || len(metas) != 1 || metas[0].Missing || metas[0].Type != "blob" {
			t.Fatalf("CatFileBatchCheck = (%+v, %v)", metas, err)
		}
		blobs, err := runner.CatFileBatch(t.Context(), repo, []string{metas[0].OID}, 1024)
		if err != nil || len(blobs) != 1 || string(blobs[0]) != "world\n" {
			t.Fatalf("CatFileBatch = (%q, %v)", blobs, err)
		}
	})

	t.Run("AskPassPreserved", func(t *testing.T) {
		ap, err := NewAskPassServer(func(_ context.Context, req AskPassRequest) (AskPassResponse, error) {
			if req.Kind != AskPassHTTPSSecret {
				return AskPassResponse{Cancelled: true}, fmt.Errorf("unexpected kind %q", req.Kind)
			}
			return AskPassResponse{Value: "top-secret-token"}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ap.Close() })

		helperPath := filepath.Join(t.TempDir(), "askpass-helper")
		if err := os.WriteFile(helperPath, []byte("#!/bin/sh\nprintf 'HELPER_PROMPT=%s\\n' \"$1\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		ap.SetExecutable(helperPath)

		runner := NewRunnerWithOptions(1, RunnerOptions{
			GitSource:     gitSourceCustom,
			CustomGitPath: fakeGit,
			AskPass:       ap,
		})
		t.Cleanup(runner.Close)

		out, err := runner.Run(t.Context(), t.TempDir(), "askpass")
		if err != nil {
			t.Fatalf("AskPass Run failed: %v", err)
		}
		gotEnv := make(map[string]string)
		for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				gotEnv[k] = v
			}
		}
		if gotEnv["GIT_ASKPASS"] != helperPath || gotEnv["HELPER_PROMPT"] != "Password for 'https://example.invalid': " {
			t.Fatalf("unexpected AskPass child output: %q", out)
		}
		var respBuf strings.Builder
		handled, code := RunAskPassHelper(
			[]string{gotEnv["HELPER_PROMPT"]},
			func(k string) string { return gotEnv[k] },
			&respBuf,
		)
		if !handled || code != 0 || respBuf.String() != "top-secret-token\n" {
			t.Fatalf("RunAskPassHelper = (%v, %d, %q), want (true, 0, \"top-secret-token\\n\")", handled, code, respBuf.String())
		}
	})
}

func collectFilesUnder(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				rel = p
			}
			files = append(files, rel)
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return files, err
}

func TestUnixCancelGitLFSStatusLeavesNoTruncatedLFSObject(t *testing.T) {
	runner := NewRunner(1)
	t.Cleanup(runner.Close)
	if !runner.HasLFS() {
		t.Skip("git-lfs is unavailable")
	}

	for _, tc := range []struct {
		name           string
		disableProcess bool
	}{
		{name: "CleanFilter", disableProcess: true},
		{name: "FilterProcess", disableProcess: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, git := newTestRepo(t)
			if _, err := runner.Run(t.Context(), repo, "lfs", "install", "--local"); err != nil {
				t.Skipf("git lfs install --local unavailable: %v", err)
			}
			if tc.disableProcess {
				git("config", "--unset-all", "filter.lfs.process")
			}
			writeTestFile(t, repo, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
			ptr := "version https://git-lfs.github.com/spec/v1\n" +
				"oid sha256:0000000000000000000000000000000000000000000000000000000000000000\n" +
				"size 1\n"
			blobOID, err := runner.RunWithStdin(t.Context(), repo, []byte(ptr), "hash-object", "-w", "--stdin")
			if err != nil {
				t.Fatal(err)
			}
			git("add", ".gitattributes")
			git("update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(blobOID)+",large.bin")
			git("commit", "-m", "initial lfs pointer")

			// Create a large sparse working-tree file so git --no-optional-locks status
			// streams enough bytes through git-lfs clean/filter-process to cancel mid-clean.
			bigPath := filepath.Join(repo, "large.bin")
			f, err := os.Create(bigPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(256 << 20); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}

			lfsObjectsDir := filepath.Join(repo, ".git", "lfs", "objects")
			lfsTmpDir := filepath.Join(repo, ".git", "lfs", "tmp")

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)
			go func() {
				_, err := runner.RunBytes(ctx, repo, "--no-optional-locks", "status", "--porcelain=v2", "-z")
				done <- err
			}()

			// Wait until git-lfs starts writing into .git/lfs/tmp/ (mid-clean barrier),
			// then cancel immediately.
			sawTmp := false
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				tmpFiles, _ := collectFilesUnder(lfsTmpDir)
				if len(tmpFiles) > 0 {
					sawTmp = true
					cancel()
					break
				}
				select {
				case err := <-done:
					t.Fatalf("git status finished before git-lfs tmp file appeared: err=%v", err)
				default:
				}
				time.Sleep(time.Millisecond)
			}
			if !sawTmp {
				cancel()
				t.Fatal("timed out waiting for git-lfs to start cleaning into .git/lfs/tmp")
			}

			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled git-lfs status = %v, want context.Canceled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled git-lfs status hung")
			}

			// Allow a brief settle window to prove no orphan git-lfs deposits an object later.
			time.Sleep(150 * time.Millisecond)

			objFiles, err := collectFilesUnder(lfsObjectsDir)
			if err != nil {
				t.Fatal(err)
			}
			tmpFiles, err := collectFilesUnder(lfsTmpDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("post-cancel inventory: objects=%v tmp=%v", objFiles, tmpFiles)
			if len(objFiles) != 0 {
				t.Fatalf("cancelling git status mid-clean deposited truncated LFS object(s): %v", objFiles)
			}
		})
	}
}
