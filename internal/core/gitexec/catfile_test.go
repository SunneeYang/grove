package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func pooledWorkerPID(r *Runner, repo string, mode catFileMode) int {
	key := filepath.Clean(repo)
	r.catfile.mu.Lock()
	defer r.catfile.mu.Unlock()
	for _, e := range r.catfile.entries {
		if e.repoKey != key {
			continue
		}
		var w *catFileWorker
		if mode == catFileModeCheck {
			w = e.check
		} else {
			w = e.batch
		}
		if w != nil && w.cmd != nil && w.cmd.Process != nil {
			return w.cmd.Process.Pid
		}
	}
	return 0
}

func TestCatFileBatchCheckAndIndexInvalidation(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "a.txt", "v1\n")
	git("add", "--", "a.txt")
	git("commit", "-m", "c1")
	oidV1 := strings.TrimSpace(git("rev-parse", "HEAD:a.txt"))

	runner := NewRunner(4)
	defer runner.Close()

	metas, err := runner.CatFileBatchCheck(t.Context(), repo, []string{"HEAD:a.txt", ":a.txt", "HEAD:missing.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 3 ||
		metas[0] != (CatFileMeta{OID: oidV1, Type: "blob", Size: 3}) ||
		metas[1] != (CatFileMeta{OID: oidV1, Type: "blob", Size: 3}) ||
		!metas[2].Missing {
		t.Fatalf("unexpected metas: %+v", metas)
	}
	pid1 := pooledWorkerPID(runner, repo, catFileModeCheck)
	if pid1 == 0 {
		t.Fatal("expected pooled batch-check worker")
	}

	// Second query without index edits must reuse the same worker process.
	metas, err = runner.CatFileBatchCheck(t.Context(), repo, []string{":a.txt"})
	if err != nil || len(metas) != 1 || metas[0].OID != oidV1 {
		t.Fatalf("reused check = %+v, err = %v", metas, err)
	}
	if pid2 := pooledWorkerPID(runner, repo, catFileModeCheck); pid2 != pid1 {
		t.Fatalf("expected worker reuse pid %d, got %d", pid1, pid2)
	}

	// Update index: worker must detect .git/index change and restart cleanly.
	writeTestFile(t, repo, "a.txt", "v2-updated\n")
	git("add", "--", "a.txt")
	oidV2 := strings.TrimSpace(git("rev-parse", ":a.txt"))
	metas, err = runner.CatFileBatchCheck(t.Context(), repo, []string{":a.txt"})
	if err != nil || len(metas) != 1 || metas[0].OID != oidV2 || metas[0].Size != 11 {
		t.Fatalf("after index update = %+v, err = %v (want %s)", metas, err, oidV2)
	}
	waitProcessGone(t, pid1)

	// Same-size index edit immediately after must also be detected via os.SameFile.
	pidV2 := pooledWorkerPID(runner, repo, catFileModeCheck)
	writeTestFile(t, repo, "a.txt", "v3-updated\n")
	git("add", "--", "a.txt")
	oidV3 := strings.TrimSpace(git("rev-parse", ":a.txt"))
	metas, err = runner.CatFileBatchCheck(t.Context(), repo, []string{":a.txt"})
	if err != nil || len(metas) != 1 || metas[0].OID != oidV3 || metas[0].Size != 11 {
		t.Fatalf("after same-size index update = %+v, err = %v (want %s)", metas, err, oidV3)
	}
	waitProcessGone(t, pidV2)

	// Linked worktree index invalidation & ResolveGitDir / ResolveCommonDir.
	linked := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", "-b", "wt", "--", linked)
	gotCommon, ok := ResolveCommonDir(linked)
	wantCommon, err := filepath.Abs(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	realGot, _ := filepath.EvalSymlinks(gotCommon)
	realWant, _ := filepath.EvalSymlinks(wantCommon)
	if !ok || realGot != realWant {
		t.Fatalf("ResolveCommonDir(%q) = %q (%v), want %q", linked, gotCommon, ok, wantCommon)
	}
	metas, err = runner.CatFileBatchCheck(t.Context(), linked, []string{":a.txt"})
	if err != nil || len(metas) != 1 || metas[0].OID != oidV1 {
		t.Fatalf("linked initial check = %+v, err = %v", metas, err)
	}
	writeTestFile(t, linked, "a.txt", "linked-edit\n")
	if _, err := runner.Run(t.Context(), linked, "add", "--", "a.txt"); err != nil {
		t.Fatal(err)
	}
	oidLinked := strings.TrimSpace(func() string {
		out, err := runner.Run(t.Context(), linked, "rev-parse", ":a.txt")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}())
	metas, err = runner.CatFileBatchCheck(t.Context(), linked, []string{":a.txt"})
	if err != nil || len(metas) != 1 || metas[0].OID != oidLinked {
		t.Fatalf("linked after index edit = %+v, err = %v (want %s)", metas, err, oidLinked)
	}

	// Newline-containing specs fall back to one-shot -Z mode cleanly.
	if runtime.GOOS != "windows" {
		nlName := "line\nbreak.txt"
		writeTestFile(t, repo, nlName, "newline-file\n")
		git("add", "--", nlName)
		oidNL := strings.TrimSpace(git("rev-parse", ":"+nlName))
		metas, err = runner.CatFileBatchCheck(t.Context(), repo, []string{":" + nlName, "HEAD:missing\nname"})
		if err != nil || len(metas) != 2 || metas[0].OID != oidNL || metas[0].Size != 13 || !metas[1].Missing {
			t.Fatalf("newline spec fallback = %+v, err = %v", metas, err)
		}
	}
}

func TestCatFileBatchReuseLimitsRestartAndConcurrency(t *testing.T) {
	repo, _ := newTestRepo(t)
	runner := NewRunner(4)
	defer runner.Close()

	payloads := [][]byte{
		{},
		[]byte("binary\x00\xff\r\npayload"),
		bytes.Repeat([]byte("chunk-"), 1024),
	}
	oids := make([]string, len(payloads))
	for i, p := range payloads {
		out, err := runner.RunBytesWithStdin(t.Context(), repo, p, "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		oids[i] = strings.TrimSpace(string(out))
	}

	got, err := runner.CatFileBatch(t.Context(), repo, oids, 64<<10)
	if err != nil || len(got) != len(payloads) {
		t.Fatalf("CatFileBatch = len %d, err = %v", len(got), err)
	}
	for i := range payloads {
		if !bytes.Equal(got[i], payloads[i]) {
			t.Fatalf("blob %d mismatch: got %d bytes, want %d", i, len(got[i]), len(payloads[i]))
		}
	}
	pid1 := pooledWorkerPID(runner, repo, catFileModeBatch)
	if pid1 == 0 {
		t.Fatal("expected pooled batch worker")
	}

	// Second call reuses the same worker process.
	got2, err := runner.CatFileBatch(t.Context(), repo, oids[:2], 64<<10)
	if err != nil || !bytes.Equal(got2[1], payloads[1]) {
		t.Fatalf("reused CatFileBatch = %v", err)
	}
	if pid2 := pooledWorkerPID(runner, repo, catFileModeBatch); pid2 != pid1 {
		t.Fatalf("expected worker reuse pid %d, got %d", pid1, pid2)
	}

	// Kill pooled worker externally to simulate unexpected EOF/death -> must auto-restart and reap cleanly.
	if runtime.GOOS != "windows" {
		killProcessForTest(pid1)
		got3, err := runner.CatFileBatch(t.Context(), repo, oids[:2], 64<<10)
		if err != nil || !bytes.Equal(got3[1], payloads[1]) {
			t.Fatalf("auto-restart after kill failed: %v", err)
		}
		waitProcessGone(t, pid1)
		if pid3 := pooledWorkerPID(runner, repo, catFileModeBatch); pid3 == 0 || pid3 == pid1 {
			t.Fatalf("expected new worker pid after kill, got %d (old %d)", pid3, pid1)
		}
	}

	// Size limit rejection must fail cleanly without poisoning subsequent calls.
	if _, err := runner.CatFileBatch(t.Context(), repo, oids[2:], 100); err == nil {
		t.Fatal("expected error for oversized blob")
	}
	got4, err := runner.CatFileBatch(t.Context(), repo, oids[1:2], 64<<10)
	if err != nil || !bytes.Equal(got4[0], payloads[1]) {
		t.Fatalf("call after size-limit error failed: %v", err)
	}

	// Missing OID returns error cleanly.
	if _, err := runner.CatFileBatch(t.Context(), repo, []string{"0000000000000000000000000000000000000000"}, 64<<10); err == nil {
		t.Fatal("expected error for missing OID")
	}

	// Concurrent callers under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				res, err := runner.CatFileBatch(t.Context(), repo, oids, 64<<10)
				if err != nil || len(res) != len(payloads) || !bytes.Equal(res[2], payloads[2]) {
					t.Errorf("concurrent CatFileBatch failed: err=%v", err)
				}
				metas, err := runner.CatFileBatchCheck(t.Context(), repo, oids)
				if err != nil || len(metas) != len(oids) || metas[2].Size != int64(len(payloads[2])) {
					t.Errorf("concurrent CatFileBatchCheck failed: err=%v", err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestCatFilePoolLRUEvictionAndIdleExpiry(t *testing.T) {
	runner := NewRunner(4)
	// Keep idleTimeout long while populating 5 repos so slow git startup under
	// -race or Windows never expires earlier entries before LRU eviction runs.
	runner.catfile.idleTimeout = 30 * time.Second
	defer runner.Close()

	repos := make([]string, 5)
	oids := make([]string, 5)
	for i := range repos {
		repo, _ := newTestRepo(t)
		out, err := runner.RunBytesWithStdin(t.Context(), repo, []byte(fmt.Sprintf("repo-%d", i)), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		repos[i] = repo
		oids[i] = strings.TrimSpace(string(out))
	}

	// Populate 4 repos (fills LRU capacity).
	pids := make([]int, 5)
	for i := range 4 {
		if _, err := runner.CatFileBatch(t.Context(), repos[i], []string{oids[i]}, 1024); err != nil {
			t.Fatal(err)
		}
		pids[i] = pooledWorkerPID(runner, repos[i], catFileModeBatch)
		if pids[i] == 0 {
			t.Fatalf("repo %d worker not pooled", i)
		}
	}
	// 5th repo must evict repo 0 cleanly.
	if _, err := runner.CatFileBatch(t.Context(), repos[4], []string{oids[4]}, 1024); err != nil {
		t.Fatal(err)
	}
	pids[4] = pooledWorkerPID(runner, repos[4], catFileModeBatch)
	waitProcessGone(t, pids[0])

	runner.catfile.mu.Lock()
	poolLen := len(runner.catfile.entries)
	runner.catfile.mu.Unlock()
	if poolLen != 4 {
		t.Fatalf("pool entries = %d, want 4", poolLen)
	}

	// Explicit eviction closes that repo's worker immediately.
	runner.EvictCatFile(repos[1])
	waitProcessGone(t, pids[1])
	if got := pooledWorkerPID(runner, repos[1], catFileModeBatch); got != 0 {
		t.Fatalf("repo 1 worker still pooled after EvictCatFile: pid %d", got)
	}

	// Shorten idle timeout and touch remaining repos to arm fast expiry timers.
	runner.catfile.mu.Lock()
	runner.catfile.idleTimeout = 80 * time.Millisecond
	runner.catfile.mu.Unlock()
	for i := 2; i < 5; i++ {
		if _, err := runner.CatFileBatch(t.Context(), repos[i], []string{oids[i]}, 1024); err != nil {
			t.Fatal(err)
		}
	}

	// Wait for idle timer expiry -> all remaining pooled workers must exit cleanly.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runner.catfile.mu.Lock()
		poolLen = len(runner.catfile.entries)
		runner.catfile.mu.Unlock()
		if poolLen == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if poolLen != 0 {
		t.Fatalf("pool entries after idle expiry = %d, want 0", poolLen)
	}
	for i := 2; i < 5; i++ {
		waitProcessGone(t, pids[i])
	}

	// Cancelled context returns promptly.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runner.CatFileBatch(cancelled, repos[0], []string{oids[0]}, 1024); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled CatFileBatch = %v", err)
	}
	if _, err := runner.CatFileBatchCheck(cancelled, repos[0], []string{oids[0]}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled CatFileBatchCheck = %v", err)
	}
}

func BenchmarkCatFileBatchPersistent(b *testing.B) {
	b.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := b.TempDir()
	setup := NewRunner(2)
	defer setup.Close()
	git := func(args ...string) {
		b.Helper()
		if _, err := setup.Run(b.Context(), repo, args...); err != nil {
			b.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "--template=", "--initial-branch=main")
	git("config", "user.name", "Bench")
	git("config", "user.email", "bench@example.invalid")

	const count = 16
	specs := make([]string, count)
	oids := make([]string, count)
	for i := range count {
		name := fmt.Sprintf("file-%02d.txt", i)
		payload := bytes.Repeat([]byte(fmt.Sprintf("line-%02d-payload\n", i)), 256)
		if err := os.WriteFile(filepath.Join(repo, name), payload, 0o600); err != nil {
			b.Fatal(err)
		}
		specs[i] = "HEAD:" + name
	}
	git("add", "--", ".")
	git("commit", "-m", "seed")
	for i := range count {
		out, err := setup.Run(b.Context(), repo, "rev-parse", specs[i])
		if err != nil {
			b.Fatal(err)
		}
		oids[i] = strings.TrimSpace(out)
	}

	b.Run("Persistent", func(b *testing.B) {
		runner := NewRunner(4)
		defer runner.Close()
		// Warm worker once outside timed loop? No, include steady-state amortization directly across b.Loop().
		i := 0
		for b.Loop() {
			a := i % count
			c := (i + 1) % count
			i++
			metas, err := runner.CatFileBatchCheck(b.Context(), repo, []string{specs[a], specs[c]})
			if err != nil || len(metas) != 2 || metas[0].Missing || metas[1].Missing {
				b.Fatalf("CatFileBatchCheck: %+v, %v", metas, err)
			}
			blobs, err := runner.CatFileBatch(b.Context(), repo, []string{metas[0].OID, metas[1].OID}, 16<<20)
			if err != nil || len(blobs) != 2 || len(blobs[0]) == 0 {
				b.Fatalf("CatFileBatch: %v", err)
			}
		}
	})

	b.Run("OneShot", func(b *testing.B) {
		runner := NewRunner(4)
		defer runner.Close()
		i := 0
		for b.Loop() {
			a := i % count
			c := (i + 1) % count
			i++
			checkIn := []byte(specs[a] + "\n" + specs[c] + "\n")
			checkOut, err := runner.RunBytesWithStdin(b.Context(), repo, checkIn, "--no-optional-locks", "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
			if err != nil {
				b.Fatal(err)
			}
			metas, err := parseCatFileMetaOutput(checkOut, '\n', 2)
			if err != nil {
				b.Fatal(err)
			}
			batchIn := []byte(metas[0].OID + "\n" + metas[1].OID + "\n")
			batchOut, err := runner.RunBytesWithStdin(b.Context(), repo, batchIn, "--no-optional-locks", "cat-file", "--batch")
			if err != nil {
				b.Fatal(err)
			}
			pos := 0
			for _, m := range metas {
				nl := bytes.IndexByte(batchOut[pos:], '\n')
				if nl < 0 {
					b.Fatal("truncated header")
				}
				fields := strings.Fields(string(batchOut[pos : pos+nl]))
				sz, err := strconv.ParseInt(fields[2], 10, 64)
				if err != nil || sz != m.Size {
					b.Fatalf("size mismatch: %v vs %d", err, m.Size)
				}
				pos += nl + 1 + int(sz) + 1
			}
		}
	})
}
