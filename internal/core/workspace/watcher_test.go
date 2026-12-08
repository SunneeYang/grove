//go:build darwin

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"grove/internal/core/model"
)

func TestRepoWatcherExternalGit(t *testing.T) {
	f := newFixture(t)
	repo := f.init("repo")
	f.commit(repo, "initial")
	linked := filepath.Join(f.parent, "linked")
	const debounce = 80 * time.Millisecond
	changed := make(chan string, 16)
	w, err := NewRepoWatcher(debounce, func(path string) { changed <- path })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.SetRepos([]model.RepoSummary{{Path: repo}})

	quiet := func(step string) {
		t.Helper()
		select {
		case path := <-changed:
			t.Fatalf("%s: unexpected callback for %q", step, path)
		case <-time.After(2 * debounce):
		}
	}
	expect := func(step string) {
		t.Helper()
		select {
		case path := <-changed:
			if path != repo {
				t.Fatalf("%s: callback for %q, want %q", step, path, repo)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("%s: missing callback", step)
		}
		quiet(step + " debounce")
	}

	f.commit(repo, "external commit")
	expect("git commit")
	f.git(repo, "switch", "-c", "agent/topic")
	expect("git switch -c")
	f.write(repo, "staged", "stage this")
	quiet("pure working-tree edit")
	f.git(repo, "add", "staged")
	expect("git add")
	f.git(repo, "worktree", "add", "-b", "linked", "--", linked)
	expect("git worktree add")
	f.write(linked, "linked-stage", "stage in linked worktree")
	f.git(linked, "add", "linked-stage")
	expect("linked worktree index")
	f.git(repo, "worktree", "remove", "--force", "--", linked)
	expect("git worktree remove")
	f.git(repo, "update-ref", "refs/remotes/origin/agent/topic", "HEAD~")
	expect("new remote ref directories")
	f.git(repo, "update-ref", "refs/remotes/origin/agent/topic", "HEAD")
	expect("existing nested remote ref")
	f.git(repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "stash", "push")
	expect("git stash")
	f.git(repo, "stash", "drop")
	expect("git stash drop")
	for _, target := range []string{"HEAD", "HEAD~", "HEAD"} {
		f.git(repo, "update-ref", "--create-reflog", "refs/orca/checkpoints/worker", target)
		quiet("hidden checkpoint")
	}
	w.SetRepos(nil)
	f.commit(repo, "no longer watched")
	quiet("removed repository")
}

func TestRepoWatcherClose(t *testing.T) {
	f := newFixture(t)
	repo := f.init("repo")
	f.commit(repo, "initial")
	fdCount := func() int {
		t.Helper()
		entries, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := fdCount()
	w, err := NewRepoWatcher(time.Hour, func(string) { t.Error("callback after close") })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.SetRepos([]model.RepoSummary{{Path: repo}})
	if count := fdCount(); count <= before+1 {
		t.Fatalf("no metadata descriptors open: before=%d watching=%d", before, count)
	}
	w.SetRepos(nil)
	if count := fdCount(); count != before+1 {
		t.Fatalf("SetRepos leaked metadata descriptors: before=%d after=%d", before, count)
	}
	w.SetRepos([]model.RepoSummary{{Path: repo}})
	f.commit(repo, "event just before closing")
	w.Close()
	w.Close()
	w.SetRepos([]model.RepoSummary{{Path: repo}})
	if _, err := unix.FcntlInt(uintptr(w.queue), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("queue descriptor still open: %v", err)
	}
	if count := fdCount(); count != before {
		t.Fatalf("Close leaked descriptors: before=%d after=%d", before, count)
	}
}
