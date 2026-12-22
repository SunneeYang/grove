package mobile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
	"grove/internal/remote/runtime"
)

type peerFixture struct {
	*Controller
	host      *runtime.Manager
	dir, repo string
	git       func(...string) string
	put       func(string, string)
	key       app.RepoKey
}

func newPeerFixture(t *testing.T) peerFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(2)
	t.Cleanup(runner.Close)
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Grove Test")
	git("config", "user.email", "test@example.invalid")
	put("a", "old\n")
	git("add", "a")
	git("commit", "-m", "base")
	bare := filepath.Join(t.TempDir(), "origin.git")
	git("init", "--bare", bare)
	git("remote", "add", "origin", bare)
	git("push", "-u", "origin", "main")
	put("a", "one\n")
	cfg := config.Default()
	cfg.Roots = []string{root}
	bus := eventbus.New()
	local := app.NewServices(cfg, bus)
	t.Cleanup(local.Close)
	host := runtime.NewManager(runtime.Options{Config: cfg, LocalServices: local, LocalBus: bus, AuthStoreDir: t.TempDir()})
	t.Cleanup(host.Close)
	host.Start(t.Context())
	if _, err := host.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	oldKeys, oldMissing := Secrets, SecretNotFound
	t.Cleanup(func() { Secrets, SecretNotFound = oldKeys, oldMissing })
	Secrets, SecretNotFound = vault{}, os.ErrNotExist
	dir := t.TempDir()
	c, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	f := peerFixture{Controller: c, host: host, repo: repo, dir: dir, git: git, put: put}
	f.pair(t)
	s := waitState(t, c, connected)
	f.key = app.RepoKey{HostID: s.Hosts[0].Meta.ID, Path: repo}
	c.Actions().Select(f.key)
	idle(t, c, false)
	return f
}

func connected(s State) bool {
	return s.Busy == "" && len(s.Hosts) == 1 && s.Hosts[0].Status == app.HostOnline && len(s.Hosts[0].Repos) > 0
}
func (f peerFixture) pair(t *testing.T) {
	t.Helper()
	win, err := f.host.GeneratePairingInvite("", 0)
	if err != nil {
		t.Fatal(err)
	}
	a := f.Actions()
	a.Preview(win.InviteURI)
	inv := f.Snapshot().Invitation
	if inv == nil {
		t.Fatal("missing preview")
	}
	a.Pair(inv.ID, "test", nil)
}

func TestPeerScopedReview(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	s := c.Snapshot()
	c.ResumeNow()
	if c.Snapshot().Target != s.Target {
		t.Fatal("activation revoked confirmation")
	}
	f.put("tool.bin", "\x00\x01binary")
	f.put("unrelated.log", "new\n")
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	if !s.CanWrite || !s.CanPush || f.git("diff", "--cached", "--name-only") != "a" {
		t.Fatal("unrelated change blocked single-path stage")
	}
	a.StageAll(s.Target, false)
	s = idle(t, c, true)
	if !strings.Contains(s.Error, "tool.bin") || f.git("diff", "--cached", "--name-only") != "a" {
		t.Fatalf("batch partially applied or imprecise error: %s", s.Error)
	}
	a.Fetch(s.Target)
	s = idle(t, c, false)
	f.put("a", "two\n")
	a.Commit(s.Target, "verified index", false, false)
	s = idle(t, c, false)
	if f.git("show", "HEAD:a") != "one" || f.git("diff", "--name-only") != "a" {
		t.Fatal("commit did not use reviewed index")
	}
	f.put("a", "six\n")
	a.Discard(s.Target, "a")
	s = idle(t, c, true)
	if f.git("diff", "--name-only") != "a" {
		t.Fatal("discard accepted same-length changed text")
	}
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	f.put("a", "ten\n")
	f.git("add", "a")
	a.Commit(s.Target, "wrong index", false, false)
	s = idle(t, c, true)
	if f.git("log", "-1", "--format=%s") != "verified index" {
		t.Fatal("same-size index substitution")
	}
	a.Stage(s.Target, "tool.bin", false)
	s = idle(t, c, true)
	if !strings.Contains(s.Error, "tool.bin") {
		t.Fatalf("unverified file: %q", s.Error)
	}
	a.History(s.Target, false)
	s = idle(t, c, false)
	hash := s.Graph[0].Hash
	a.Detail(s.Target, hash)
	s = idle(t, c, false)
	if !s.CanWrite || !s.CanPush {
		t.Fatal("viewing commit detail disabled repo writes")
	}
	a.ShowFile(s.Target, File{Path: "a", Commit: hash}, Options{})
	s = idle(t, c, false)
	// History file diff mutations must stay strictly read-only.
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, true)
	a.DiscardHunk(s.Target, s.File, 0)
	s = idle(t, c, true)
	a.Stage(s.Target, "a", false)
	s = idle(t, c, true)
	a.Discard(s.Target, "a")
	s = idle(t, c, true)
	a.ShowFile(s.Target, File{}, Options{})
	s = idle(t, c, false)
	if s.Commit == nil || !s.CanWrite || s.File.Path != "" {
		t.Fatal("history back lost detail or disabled writes")
	}
	// Working-tree and repo writes remain allowed while viewing Commit detail.
	a.Fetch(s.Target)
	s = idle(t, c, false)
	if s.Commit == nil || !s.CanWrite {
		t.Fatal("repo write while viewing commit detail failed")
	}
	a.ShowFile(s.Target, File{Path: "a", Staged: true}, Options{})
	s = idle(t, c, false)
	if s.Commit != nil || len(s.CommitFiles) > 0 || !s.CanWrite {
		t.Fatal("working file locked after detail")
	}
	a.Detail(s.Target, hash)
	a.ShowFile(c.Snapshot().Target, File{Path: "a", Staged: true}, Options{})
	s = idle(t, c, false)
	if s.Commit != nil || s.LoadingHistory || !s.CanWrite {
		t.Fatal("stale detail restored")
	}
	a.Detail(s.Target, hash)
	s = idle(t, c, false)
	a.ShowFile(s.Target, File{Path: "a", Commit: hash}, Options{})
	idle(t, c, false)
	f.git("commit", "-m", "new HEAD")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	if s.Commit != nil || s.File.Path != "" || s.Diff != nil || !s.CanWrite || len(s.Graph) == 0 || s.Graph[0].Hash != s.Target.Head || s.Graph[0].Hash == hash {
		t.Fatalf("HEAD change did not clear stale detail or reload history: graph=%d commit=%v file=%v diff=%v canWrite=%v", len(s.Graph), s.Commit, s.File, s.Diff, s.CanWrite)
	}
}

type unavailableKeys struct {
	getErr, setErr error
	writes         int
}

func (k *unavailableKeys) Get(string) ([]byte, error) { return nil, k.getErr }
func (k *unavailableKeys) Set(string, []byte) error   { k.writes++; return k.setErr }

func TestPeerReviewPayloadAndBatch(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	s := c.Snapshot()
	f.put("another", "data\n")
	a.StageAll(s.Target, false)
	s = idle(t, c, true)
	if f.git("diff", "--cached", "--name-only") != "" {
		t.Fatal("batch silently skipped new target")
	}
	f.put("large", strings.Repeat("private-payload\n", 6000))
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	c.mu.Lock()
	summary := c.review.summary
	c.mu.Unlock()
	b, err := json.Marshal(summary)
	if err != nil || len(b) > 4096 || bytes.Contains(b, []byte("private-payload")) {
		t.Fatalf("unexpected review payload length %d err %v", len(b), err)
	}
	a.Stage(s.Target, "large", false)
	s = idle(t, c, true)
	if !strings.Contains(s.Error, "truncated") || !strings.Contains(s.Error, "large") {
		t.Fatalf("missing truncation reason %q", s.Error)
	}
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	a.StageAll(s.Target, true)
	s = idle(t, c, false)
	if f.git("diff", "--cached", "--name-only") != "" {
		t.Fatal("unrelated truncated file blocked unstage")
	}
}

func TestPeerKeyRecovery(t *testing.T) {
	f := newPeerFixture(t)
	f.Actions().Pin(f.key)
	idle(t, f.Controller, false)
	f.Close()
	cert := filepath.Join(f.dir, "grove", "remote_auth", "client-cert.pem")
	old, err := os.ReadFile(cert)
	if err != nil {
		t.Fatal(err)
	}
	missing := errors.New("mobile vault: not found")
	SecretNotFound = missing
	for _, k := range []*unavailableKeys{
		{getErr: errors.New("SECRET read failure")},
		{getErr: fmt.Errorf("wrapped: %w", missing), setErr: errors.New("SECRET write failure")},
	} {
		Secrets = k
		c, err := Open(f.dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		f.Controller = c
		f.pair(t)
		s := idle(t, c, true)
		c.Close()
		if !strings.Contains(s.Error, "key storage") || strings.Contains(s.Error, "SECRET") || strings.Contains(s.Error, "grove-pair://") {
			t.Fatalf("unsafe key error %q", s.Error)
		}
		if k.setErr == nil && k.writes != 0 {
			t.Fatal("hard read error replaced identity")
		}
		if got, err := os.ReadFile(cert); err != nil || !bytes.Equal(got, old) {
			t.Fatal("credential error replaced certificate")
		}
	}
	Secrets, SecretNotFound = vault{}, os.ErrNotExist
	c, err := Open(f.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	f.Controller = c
	waitState(t, c, func(s State) bool {
		return len(s.Hosts) == 1 && strings.Contains(s.Hosts[0].LastError, "scan the QR code again")
	})
	f.pair(t)
	s := waitState(t, c, connected)
	if s.Hosts[0].Meta.ID != f.key.HostID || !s.Pinned[f.key] {
		t.Fatal("repair duplicated host or forgot pins")
	}
	if got, err := os.ReadFile(cert); err != nil || bytes.Equal(got, old) {
		t.Fatal("missing replacement certificate")
	}
}

func TestPeerPauseAndClose(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	s := c.Snapshot()
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	f.git("config", "remote.origin.receivepack", `"$GIT_ASKPASS" "Password:" >/dev/null && git-receive-pack`)
	a.Commit(s.Target, "before pause", false, true)
	waitState(t, c, func(s State) bool { return s.Prompt != nil && s.Prompt.Action == "Push" })
	c.Pause()
	s = idle(t, c, true)
	if s.Prompt != nil || s.CanWrite || s.Committed == nil || !strings.Contains(s.Error, "Commit succeeded") || f.git("rev-parse", "HEAD") == f.git("rev-parse", "origin/main") {
		t.Fatalf("pause lost commit or pushed: %s", s.Error)
	}
	c.ResumeNow()
	s = waitState(t, c, func(s State) bool { return connected(s) && s.CanWrite })
	entered, exited := make(chan struct{}), make(chan struct{})
	c.writeScoped(s.Target, "Fetch", checkScope{metadataOnly: true}, func(w write) error {
		close(entered)
		<-w.ctx.Done()
		defer close(exited)
		return w.ctx.Err()
	})
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("write did not start")
	}
	c.Close()
	select {
	case <-exited:
	default:
		t.Fatal("Close returned before write exited")
	}
}

func TestNoUnverifiedFallback(t *testing.T) {
	r := review{summary: diff.Review{}}
	if err := (checkScope{files: diff.ReviewOptions{Path: "a"}}).verify(r, r); err == nil {
		t.Fatal("legacy peer permitted unverified write")
	}
	r.repo.Worktrees = []model.WorktreeInfo{{Path: "wt", Branch: "other", HeadSHA: "123"}}
	if err := (checkScope{metadataOnly: true, removePath: "wt"}).verify(r, r); err == nil || !strings.Contains(err.Error(), "Update") {
		t.Fatalf("legacy peer permitted removal or omitted upgrade guidance: %v", err)
	}
}

func TestPeerWorktreeReview(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	wt := filepath.Join(filepath.Dir(f.repo), "linked")
	f.put("tool.bin", "\x00binary")
	f.put("a", "\x00tracked")
	f.git("branch", "other")
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)
	a.CreateWorktree(s.Target, "linked", wt, true)
	s = idle(t, c, false)
	if s.Repo.WorktreeCount != 2 || f.git("-C", wt, "rev-parse", "HEAD") != s.Target.Head {
		t.Fatal("linked worktree was not created at the reviewed HEAD")
	}
	reject := func() {
		t.Helper()
		a.RemoveWorktree(s.Target, wt)
		s = idle(t, c, true)
		if _, err := os.Stat(wt); err != nil {
			t.Fatalf("removed a changed worktree: %v", err)
		}
	}
	// Different existing branch, same path, same HEAD and unchanged refs.
	f.git("-C", wt, "switch", "other")
	reject()
	// A substitution after the controller's last read must also fail at the peer.
	svc := c.mgr.ServicesForHost(f.key.HostID)
	for _, opts := range []worktree.RemoveOptions{
		{ExpectedBranch: "linked", ExpectedHead: s.Target.Head},
		{ExpectedBranch: "other", ExpectedHead: strings.Repeat("0", len(s.Target.Head))},
	} {
		if err := svc.Worktree.SafeRemove(t.Context(), f.repo, wt, opts); err == nil {
			t.Fatal("peer accepted a substituted checkout")
		}
	}
	f.git("-C", wt, "commit", "--allow-empty", "-m", "advanced")
	reject()
	// Preserve the original worktree while an unrelated clean clone with
	// the same branch and HEAD occupies its registered path.
	if err := os.Rename(wt, wt+"-original"); err != nil {
		t.Fatal(err)
	}
	f.git("clone", "--local", "-b", "other", f.repo, wt)
	reject()
	if err := os.Rename(wt, wt+"-clone"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(wt+"-original", wt); err != nil {
		t.Fatal(err)
	}
	f.git("worktree", "lock", wt)
	reject()
	f.git("worktree", "unlock", wt)
	if err := os.WriteFile(filepath.Join(wt, "a"), []byte("dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	reject() // already displayed as dirty
	if err := os.WriteFile(filepath.Join(wt, "a"), []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.RemoveWorktree(s.Target, wt)
	s = idle(t, c, false)
	if _, err := os.Stat(wt); !os.IsNotExist(err) || s.Repo.WorktreeCount != 1 || f.git("rev-parse", "other") == "" {
		t.Fatal("expected checked removal without branch deletion")
	}
	for path, want := range map[string]string{"a": "\x00tracked", "tool.bin": "\x00binary"} {
		if data, err := os.ReadFile(filepath.Join(f.repo, path)); err != nil || string(data) != want {
			t.Fatalf("changed unrelated source file %s: %q %v", path, data, err)
		}
	}
}

func TestPeerMergeAbortReview(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	f.put("tracked.bin", "\x00initial")
	f.put("restore", "tracked\n")
	f.git("add", "tracked.bin", "restore")
	f.git("commit", "-m", "common tracked files")
	f.git("switch", "-c", "topic")
	f.git("commit", "-am", "topic")
	f.git("switch", "main")
	f.put("a", "main\n")
	f.git("add", "a")
	f.git("commit", "-m", "main")
	f.put("tool.bin", "\x00local")
	runner := gitexec.NewRunner(1)
	defer runner.Close()
	if _, err := runner.Run(t.Context(), f.repo, "merge", "topic"); err == nil {
		t.Fatal("expected conflict")
	}
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)
	if !s.Operation.HasConflicts || s.Operation.Kind != model.OpMerge {
		t.Fatal("missing merge conflict")
	}
	reject := func(reason string) {
		t.Helper()
		a.Abort(s.Target)
		s = idle(t, c, true)
		if !s.Operation.HasConflicts || !strings.Contains(s.Error, reason) {
			t.Fatalf("expected rejection %q with conflict intact, got %v %q", reason, s.Operation, s.Error)
		}
	}
	f.put("tool.bin", "\x00other")
	reject(errStale.Error())
	conflict, err := os.ReadFile(filepath.Join(f.repo, "a"))
	if err != nil {
		t.Fatal(err)
	}
	f.put("a", strings.Replace(string(conflict), "main", "edit", 1))
	reject(errStale.Error())
	f.put("a", string(conflict))
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	f.put("added", "data\n")
	f.git("add", "added")
	reject(errStale.Error())
	f.git("rm", "--cached", "added")
	if err := os.Remove(filepath.Join(f.repo, "added")); err != nil {
		t.Fatal(err)
	}
	f.put("tracked.bin", "\x00changed")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	reject("tracked.bin")
	f.put("tracked.bin", "\x00initial")
	f.git("rm", "--cached", "restore")
	f.put("restore", "\x00private")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	reject("restore")
	f.put("restore", "tracked\n")
	f.git("add", "restore")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.Abort(s.Target)
	s = idle(t, c, false)
	data, err := os.ReadFile(filepath.Join(f.repo, "tool.bin"))
	if err != nil || string(data) != "\x00other" || s.Operation.InProgress || s.Operation.HasConflicts || f.git("status", "--porcelain") != "?? tool.bin" {
		t.Fatalf("merge abort failed or lost unrelated binary: %v %q %v", s.Operation, data, err)
	}
	if _, err := runner.Run(t.Context(), f.repo, "rebase", "topic"); err == nil {
		t.Fatal("expected rebase conflict")
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	if s.Operation.Kind != model.OpRebase {
		t.Fatalf("expected rebase, got %v", s.Operation)
	}
	reject("tool.bin")
}

func TestPeerResolveConflictAndSkipOperation(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	runner := gitexec.NewRunner(1)
	defer runner.Close()

	// 1. Rebase conflict with both UU and delete/modify (UD) conflicts -> resolve via ResolveConflict + Continue.
	f.put("du.txt", "base\n")
	f.git("add", "du.txt")
	f.git("commit", "-m", "base du")
	f.git("switch", "-c", "side")
	f.put("a", "side\n")
	f.git("rm", "du.txt")
	f.git("commit", "-am", "side changes")
	f.git("switch", "main")
	f.put("a", "main\n")
	f.put("du.txt", "main-edited\n")
	f.git("commit", "-am", "main changes")
	f.git("switch", "side")
	if _, err := runner.Run(t.Context(), f.repo, "rebase", "main"); err == nil {
		t.Fatal("expected rebase conflict")
	}
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)
	if !s.Operation.InProgress || !s.Operation.HasConflicts || s.Operation.Kind != model.OpRebase {
		t.Fatalf("expected rebase conflict, got %+v", s.Operation)
	}
	a.ResolveConflict(s.Target, "a", model.ConflictTheirs)
	s = idle(t, c, false)
	a.ResolveConflict(s.Target, "du.txt", model.ConflictTheirs)
	s = idle(t, c, false)
	if s.Operation.HasConflicts {
		t.Fatalf("expected conflicts cleared after ResolveConflict, got %+v", s.Operation)
	}
	a.Continue(s.Target)
	s = idle(t, c, false)
	if s.Operation.InProgress || s.Operation.HasConflicts {
		t.Fatalf("expected rebase finished after Continue, got %+v", s.Operation)
	}

	// 2. Rebase conflict -> Skip via remote Peer RPC.
	f.git("switch", "-c", "skip-branch", "main")
	f.put("a", "skip-side\n")
	f.git("commit", "-am", "skip side")
	f.git("switch", "main")
	f.put("a", "main-skip\n")
	f.git("commit", "-am", "main skip")
	f.git("switch", "skip-branch")
	if _, err := runner.Run(t.Context(), f.repo, "rebase", "main"); err == nil {
		t.Fatal("expected second rebase conflict")
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.Skip(s.Target)
	s = idle(t, c, false)
	if s.Operation.InProgress || s.Operation.HasConflicts {
		t.Fatalf("expected rebase finished after Skip, got %+v", s.Operation)
	}

	// 3. Real binary UU conflict propagates UnstagedProblem == "binary" to Change!
	f.git("switch", "-c", "bin-side", "main")
	f.put("blob.bin", "\x00\x01\x02side")
	f.git("add", "blob.bin")
	f.git("commit", "-m", "bin side")
	f.git("switch", "main")
	f.put("blob.bin", "\x00\x01\x02main")
	f.git("add", "blob.bin")
	f.git("commit", "-m", "bin main")
	if _, err := runner.Run(t.Context(), f.repo, "merge", "bin-side"); err == nil {
		t.Fatal("expected binary merge conflict")
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	var binChange *Change
	for i := range s.Changes {
		if s.Changes[i].Path == "blob.bin" {
			binChange = &s.Changes[i]
			break
		}
	}
	if binChange == nil || binChange.UnstagedProblem != "binary" {
		t.Fatalf("expected blob.bin Change.UnstagedProblem == %q, got %+v", "binary", binChange)
	}
}

func TestSetStateErrorClassifiesGitFailures(t *testing.T) {
	s := State{Repo: model.RepoSummary{Branch: "main"}}
	setStateError(&s, &gitexec.GitError{
		Cmd:      []string{"git", "push", "--porcelain", "--", "origin", "refs/heads/main:refs/heads/main"},
		Dir:      "/work/repo",
		ExitCode: 1,
		Stdout:   "!\trefs/heads/main:refs/heads/main\t[rejected] (fetch first)\n",
		Stderr:   "error: failed to push some refs to 'origin'\n",
	})
	if s.ErrorDiagnosis == nil || s.ErrorDiagnosis.Kind != app.GitErrorPushRemoteAhead {
		t.Fatalf("expected push_remote_ahead diagnosis, got %+v", s.ErrorDiagnosis)
	}
	if !strings.Contains(strings.ToLower(s.Error), "remote has newer commits") {
		t.Fatalf("s.Error = %q, want remote-ahead summary", s.Error)
	}
	if len(s.ErrorDiagnosis.Actions) < 2 || s.ErrorDiagnosis.Actions[0].Kind != app.ErrorActionPullRebase {
		t.Fatalf("unexpected recovery actions: %+v", s.ErrorDiagnosis.Actions)
	}

	// Unclassified errors preserve the exact message and clear ErrorDiagnosis.
	setStateError(&s, errStale)
	if s.Error != errStale.Error() || s.ErrorDiagnosis != nil {
		t.Fatalf("generic error = %q / %+v, want %q / nil", s.Error, s.ErrorDiagnosis, errStale.Error())
	}
}
