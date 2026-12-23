package branch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestListBranchesAndSwitch(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo, remote := f.remotePair()
	f.git(repo, "branch", "alpha")
	f.git(repo, "branch", "zeta")
	f.git(remote, "switch", "-c", "feature/nested")
	f.commit(remote, "feature.txt", "remote feature")
	f.git(remote, "switch", "main")
	f.commit(remote, "remote.txt", "remote ahead")
	f.git(remote, "push", "origin", "main", "feature/nested")
	f.commit(repo, "local.txt", "local ahead")
	f.git(repo, "fetch", "origin")
	f.git(repo, "remote", "set-head", "origin", "main")
	branches, err := f.service.ListBranches(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, branch := range branches {
		names = append(names, branch.Name)
	}
	if !slices.Equal(names, []string{"main", "alpha", "zeta", "origin/feature/nested", "origin/main"}) {
		t.Fatalf("branches = %q", names)
	}
	if want := (model.BranchInfo{Name: "main", FullRef: "refs/heads/main", Upstream: "origin/main", UpstreamRef: "refs/remotes/origin/main", IsCurrent: true,
		Ahead: 1, Behind: 1, HeadSHA: f.git(repo, "rev-parse", "--short", "HEAD"), LastCommit: "local ahead"}); branches[0] != want {
		t.Fatalf("current branch = %+v, want %+v", branches[0], want)
	}
	if !branches[3].IsRemote || branches[3].FullRef != "refs/remotes/origin/feature/nested" ||
		branches[3].LastCommit != "remote feature" {
		t.Fatalf("remote branch = %+v", branches[3])
	}
	f.git(repo, "update-ref", "refs/remotes/origin/feature/HEAD", "HEAD")
	branches, err = f.service.ListBranches(t.Context(), repo)
	if err != nil || !slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.Name == "origin/feature/HEAD" }) {
		t.Fatalf("ordinary /HEAD branch missing: %#v, err = %v", branches, err)
	}

	result, err := f.service.Switch(t.Context(), repo, "origin/feature/nested")
	if err != nil || result.Target != "origin/feature/nested" || result.Operation != "switch" ||
		f.git(repo, "branch", "--show-current") != "feature/nested" ||
		f.git(repo, "rev-parse", "--abbrev-ref", "@{u}") != "origin/feature/nested" {
		t.Fatalf("remote switch = %+v, err = %v", result, err)
	}
	event := f.takeEvent()
	if event.Type != model.EventBranchOperationCompleted || event.RepoPath != repo || event.Err != nil || event.At.IsZero() {
		t.Fatalf("switch event = %+v", event)
	}
	if _, err := f.service.Switch(t.Context(), repo, "refs/heads/alpha"); err != nil || f.git(repo, "branch", "--show-current") != "alpha" {
		t.Fatalf("local switch: %v", err)
	}
	if _, err := f.service.Switch(t.Context(), repo, "origin/feature/nested"); err == nil || f.git(repo, "branch", "--show-current") != "alpha" {
		t.Fatalf("remote switch with existing local branch: %v", err)
	}
	f.git(repo, "branch", "origin/feature/nested")
	if _, err := f.service.Switch(t.Context(), repo, "origin/feature/nested"); err != nil ||
		f.git(repo, "branch", "--show-current") != "origin/feature/nested" {
		t.Fatalf("switch to local branch sharing remote name: %v", err)
	}
	f.git(repo, "switch", "--detach", "HEAD")
	branches, err = f.service.ListBranches(t.Context(), repo)
	if err != nil || slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.IsCurrent }) {
		t.Fatalf("detached branches = %#v, err = %v", branches, err)
	}
}

func TestCheckoutCommit(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	tip := f.commit(repo, "base.txt", "tip")
	f.git(repo, "tag", "-a", "--no-sign", "release", "-m", "release notes", tip)
	for _, tc := range []struct{ ref, hash string }{{base, base}, {"refs/tags/release", tip}} {
		result, err := f.service.CheckoutCommit(ctx, repo, tc.ref)
		if err != nil || result.Operation != "checkout-commit" || result.Target != tc.ref ||
			f.head(repo) != tc.hash || f.git(repo, "branch", "--show-current") != "" {
			t.Fatalf("checkout %q = %+v, err = %v", tc.ref, result, err)
		}
		if event := f.takeEvent(); event.Type != model.EventBranchOperationCompleted || event.Err != nil {
			t.Fatalf("checkout event = %+v", event)
		}
	}
	f.write(repo, "base.txt", "unsaved")
	_, err := f.service.CheckoutCommit(ctx, repo, base)
	var gitErr *gitexec.GitError
	if !errors.As(err, &gitErr) || f.head(repo) != tip || f.git(repo, "status", "--porcelain") != " M base.txt" ||
		!strings.Contains(f.git(repo, "diff", "--", "base.txt"), "+unsaved") {
		t.Fatalf("conflicting detached checkout = %v", err)
	}
}

func TestStashAndSwitch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		detach bool
	}{
		{name: "branch"},
		{name: "detached commit", detach: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBranchFixture(t)
			ctx, repo := t.Context(), f.repo()
			f.git(repo, "switch", "-c", "target")
			f.commit(repo, "base.txt", "target version")
			wantHead := f.commit(repo, "new.txt", "target tracked file")
			f.git(repo, "switch", "main")
			f.write(repo, "base.txt", "old stash")
			f.git(repo, "stash", "push", "-m", "existing stash")
			existing := f.git(repo, "rev-parse", "refs/stash")
			f.write(repo, "base.txt", "staged version")
			f.git(repo, "add", "--", "base.txt")
			f.write(repo, "base.txt", "unstaged version")
			f.write(repo, "new.txt", "untracked version")
			f.git(repo, "config", "status.showUntrackedFiles", "no")
			ref, wantBranch := "target", "target"
			if tc.detach {
				ref, wantBranch = wantHead, ""
			}
			result, err := f.service.StashAndSwitch(ctx, repo, ref, tc.detach)
			if err != nil || result.Target != ref || f.head(repo) != wantHead ||
				f.git(repo, "branch", "--show-current") != wantBranch || f.git(repo, "status", "--porcelain", "-uall") != "" {
				t.Fatalf("stash and switch = %+v, err = %v", result, err)
			}
			if got := f.git(repo, "stash", "list", "--format=%gs"); got != "On main: grove: auto-stash before switching to "+ref+"\nOn main: existing stash" {
				t.Fatalf("stash list = %q", got)
			}
			for revision, want := range map[string]string{
				"stash@{0}:base.txt":   "unstaged version",
				"stash@{0}^2:base.txt": "staged version",
				"stash@{0}^3:new.txt":  "untracked version",
			} {
				if got := f.git(repo, "show", revision); got != want {
					t.Errorf("%s = %q, want %q", revision, got, want)
				}
			}
			before := f.git(repo, "stash", "list", "--format=%H")
			if f.git(repo, "rev-parse", "stash@{1}") != existing {
				t.Fatal("switch replaced the existing stash")
			}
			if _, err := f.service.StashAndSwitch(ctx, repo, "main", false); err != nil ||
				f.git(repo, "stash", "list", "--format=%H") != before || f.git(repo, "branch", "--show-current") != "main" {
				t.Fatalf("clean switch altered the stash list or failed to switch: %v", err)
			}
		})
	}
}

func TestStashAndSwitchPreservesStashWhenSwitchFails(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	head := f.head(repo)
	f.git(repo, "config", "status.showUntrackedFiles", "no")
	f.write(repo, "new.txt", "untracked only")
	_, err := f.service.StashAndSwitch(ctx, repo, "missing-branch", false)
	var gitErr *gitexec.GitError
	if !errors.As(err, &gitErr) || !strings.Contains(err.Error(), "stash saved") || f.head(repo) != head {
		t.Fatalf("failed switch = %v", err)
	}
	if got := f.git(repo, "show", "stash@{0}^3:new.txt"); got != "untracked only" {
		t.Fatalf("saved untracked file = %q", got)
	}
	if got := f.git(repo, "stash", "list", "--format=%gs"); got != "On main: grove: auto-stash before switching to missing-branch" {
		t.Fatalf("stash list = %q", got)
	}
}

func TestStashAndSwitchPreservesIgnoredFile(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	f.commit(repo, ".gitignore", "local.txt")
	f.git(repo, "switch", "-c", "target")
	f.write(repo, "local.txt", "tracked target")
	f.git(repo, "add", "--force", "--", "local.txt")
	f.git(repo, "commit", "-m", "track local.txt on target")
	f.git(repo, "switch", "main")
	f.write(repo, "local.txt", "ignored local file")
	f.write(repo, "base.txt", "tracked local edit")
	_, err := f.service.StashAndSwitch(ctx, repo, "target", false)
	if err == nil || !strings.Contains(err.Error(), "stash saved") || f.git(repo, "branch", "--show-current") != "main" {
		t.Fatalf("switch over ignored file = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "local.txt"))
	if err != nil || string(data) != "ignored local file\n" {
		t.Fatalf("ignored file = %q, err = %v", data, err)
	}
	if got := f.git(repo, "show", "stash@{0}:base.txt"); got != "tracked local edit" {
		t.Fatalf("saved tracked file = %q", got)
	}
}

func TestStashAndSwitchStopsOnUnstashedSubmoduleChanges(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo, submodule := t.Context(), f.repo(), f.repo()
	f.git(repo, "-c", "protocol.file.allow=always", "submodule", "add", "--", submodule, "sub")
	f.git(repo, "commit", "-m", "add submodule")
	f.git(repo, "branch", "target")
	f.write(filepath.Join(repo, "sub"), "base.txt", "local submodule change")
	if _, err := f.service.StashAndSwitch(ctx, repo, "target", false); !errors.Is(err, ErrDirtyWorkingTree) ||
		f.git(repo, "branch", "--show-current") != "main" || !strings.Contains(f.git(repo, "status", "--porcelain"), "sub") {
		t.Fatalf("switch with unstashed submodule changes = %v", err)
	}
}

func TestResolveRefSHA(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	tip := f.commit(repo, "base.txt", "branch tip")
	f.git(repo, "update-ref", "refs/remotes/origin/main", base)
	f.git(repo, "tag", "-a", "--no-sign", "annotated", "-m", "tag description", base)
	f.git(repo, "tag", "--no-sign", "lightweight", tip)
	for ref, want := range map[string]string{
		"main":                     tip,
		"refs/heads/main":          tip,
		"origin/main":              base,
		"refs/remotes/origin/main": base,
		"annotated":                base,
		"lightweight":              tip,
		tip[:12]:                   tip,
	} {
		if got, err := f.service.ResolveRefSHA(ctx, repo, ref); err != nil || got != want || len(got) != 40 {
			t.Errorf("resolve %q = %q, err = %v, want %q", ref, got, err, want)
		}
	}
	var gitErr *gitexec.GitError
	if got, err := f.service.ResolveRefSHA(ctx, repo, "missing-ref"); got != "" || !errors.As(err, &gitErr) {
		t.Fatalf("resolve missing ref = %q, err = %v", got, err)
	}
}

func TestCheckoutAndStashRejectInvalidRefs(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	head := f.head(repo)
	f.write(repo, "base.txt", "keep local edits")
	for _, ref := range []string{"", " ", "-", "--discard-changes", "\x00"} {
		if _, err := f.service.CheckoutCommit(ctx, repo, ref); err == nil {
			t.Errorf("checkout accepted %q", ref)
		}
		for _, detach := range []bool{false, true} {
			if _, err := f.service.StashAndSwitch(ctx, repo, ref, detach); err == nil {
				t.Errorf("stash and switch accepted %q, detach = %t", ref, detach)
			}
		}
		if _, err := f.service.ResolveRefSHA(ctx, repo, ref); err == nil {
			t.Errorf("resolve accepted %q", ref)
		}
	}
	if f.head(repo) != head || f.git(repo, "stash", "list") != "" || f.git(repo, "status", "--porcelain") != " M base.txt" {
		t.Fatal("invalid input changed the repository")
	}
}

func TestListTagsNewestFirstAndLimit(t *testing.T) {
	f := newBranchFixture(t)
	t.Setenv("GIT_AUTHOR_DATE", "2019-12-01T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T12:00:00Z")
	repo := f.repo()
	f.git(repo, "config", "tag.gpgSign", "false")
	base := f.head(repo)
	tags, err := f.service.ListTags(t.Context(), repo, 0)
	if err != nil || tags == nil || len(tags) != 0 {
		t.Fatalf("empty tag list = %#v, err = %v", tags, err)
	}

	t.Setenv("GIT_COMMITTER_DATE", "2020-01-04T12:00:00Z")
	f.commit(repo, "recent.txt", "latest commit")
	f.git(repo, "tag", "z-lightweight")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-02T12:00:00Z")
	f.git(repo, "tag", "-a", "-m", "release subject", "-m", "release body", "a-annotated", base)
	blob := f.git(repo, "rev-parse", "HEAD:base.txt")
	f.git(repo, "tag", "undated", blob)

	want := []model.TagInfo{
		{Name: "z-lightweight", HeadSHA: f.git(repo, "rev-parse", "--short", "refs/tags/z-lightweight"),
			Date: time.Date(2020, 1, 4, 12, 0, 0, 0, time.UTC), Subject: "latest commit"},
		{Name: "a-annotated", HeadSHA: f.git(repo, "rev-parse", "--short", "refs/tags/a-annotated"),
			Date: time.Date(2020, 1, 2, 12, 0, 0, 0, time.UTC), Subject: "release subject"},
		{Name: "undated", HeadSHA: f.git(repo, "rev-parse", "--short", blob)},
	}
	tags, err = f.service.ListTags(t.Context(), repo, 0)
	if err != nil || !slices.Equal(tags, want) {
		t.Fatalf("tag list = %+v, err = %v, want %+v", tags, err, want)
	}
	tags, err = f.service.ListTags(t.Context(), repo, 1)
	if err != nil || !slices.Equal(tags, want[:1]) {
		t.Fatalf("one tag = %+v, err = %v", tags, err)
	}

	var refs strings.Builder
	for i := range 100 {
		fmt.Fprintf(&refs, "create refs/tags/old-%03d %s\n", i, base)
	}
	if _, err := f.runner.RunWithStdin(t.Context(), repo, []byte(refs.String()), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ limit, count int }{{0, 100}, {-1, 100}, {200, 103}} {
		tags, err := f.service.ListTags(t.Context(), repo, tc.limit)
		if err != nil || len(tags) != tc.count || !slices.Equal(tags[:2], want[:2]) {
			t.Errorf("ListTags(%d) returned %d tags, err = %v, want %d", tc.limit, len(tags), err, tc.count)
		}
	}
}

func TestFastForward(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo, remote := f.remotePair()
	target := f.commit(remote, "upstream.txt", "upstream one")
	f.git(remote, "push", "origin", "main")
	f.git(repo, "fetch", "origin")
	result, err := f.service.FastForward(t.Context(), repo, "")
	if err != nil || !result.FastForward || result.Target != "@{u}" || f.head(repo) != target {
		t.Fatalf("fast-forward = %+v, err = %v", result, err)
	}
	result, err = f.service.FastForward(t.Context(), repo, "origin/main")
	if err != nil || result.FastForward {
		t.Fatalf("already up-to-date = %+v, err = %v", result, err)
	}
	f.commit(remote, "upstream.txt", "upstream two")
	f.git(remote, "push", "origin", "main")
	local := f.commit(repo, "local.txt", "local")
	f.git(repo, "fetch", "origin")
	result, err = f.service.FastForward(t.Context(), repo, "origin/main")
	if err == nil || result.FastForward || result.HasConflicts || f.head(repo) != local {
		t.Fatalf("diverged fast-forward = %+v, err = %v", result, err)
	}
	f.assertState(repo, model.OpNone)
}

func TestPullStrategies(t *testing.T) {
	t.Parallel()
	for _, strategy := range []model.PullStrategy{model.PullFFOnly, model.PullRebase, model.PullMerge} {
		t.Run(string(strategy), func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			repo, remote := f.remotePair()
			target := f.commit(remote, "upstream.txt", "first upstream")
			f.git(remote, "push", "origin", "main")
			result, err := f.service.Pull(t.Context(), repo, strategy)
			if err != nil || !result.FastForward || f.head(repo) != target {
				t.Fatalf("linear pull = %+v, err = %v", result, err)
			}
			target = f.commit(remote, "upstream.txt", "second upstream")
			f.git(remote, "push", "origin", "main")
			local := f.commit(repo, "local.txt", "local")
			result, err = f.service.Pull(t.Context(), repo, strategy)
			switch strategy {
			case model.PullFFOnly:
				if err == nil || f.head(repo) != local {
					t.Fatalf("ff-only pull changed a diverged branch: result = %+v, err = %v", result, err)
				}
			case model.PullRebase:
				if err != nil || f.head(repo) == local || !slices.Equal(f.parents(repo), []string{target}) {
					t.Fatalf("rebase pull = %+v, err = %v, parents = %v", result, err, f.parents(repo))
				}
			case model.PullMerge:
				if err != nil || !slices.Equal(f.parents(repo), []string{local, target}) {
					t.Fatalf("merge pull = %+v, err = %v, parents = %v", result, err, f.parents(repo))
				}
			}
			if result.FastForward || result.HasConflicts {
				t.Fatalf("diverged pull result = %+v", result)
			}
			f.assertState(repo, model.OpNone)
		})
	}
}

func TestPullRebaseAutostashesDirtyWorkingTree(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo, remote := f.remotePair()
	target := f.commit(remote, "upstream.txt", "upstream update")
	f.git(remote, "push", "origin", "main")

	// Unstaged edit to tracked base.txt and staged new file on a branch behind remote.
	baseFile := filepath.Join(repo, "base.txt")
	if err := os.WriteFile(baseFile, []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stagedFile := filepath.Join(repo, "staged.txt")
	if err := os.WriteFile(stagedFile, []byte("staged content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git(repo, "add", "staged.txt")

	result, err := f.service.Pull(t.Context(), repo, model.PullRebase)
	if err != nil || !result.FastForward || f.head(repo) != target {
		t.Fatalf("dirty pull --rebase = %+v, err = %v, head = %s, want %s", result, err, f.head(repo), target)
	}
	gotBase, err := os.ReadFile(baseFile)
	if err != nil || string(gotBase) != "local edit\n" {
		t.Fatalf("base.txt = %q, err = %v", gotBase, err)
	}
	gotStaged, err := os.ReadFile(stagedFile)
	if err != nil || string(gotStaged) != "staged content\n" {
		t.Fatalf("staged.txt = %q, err = %v", gotStaged, err)
	}
	if stashList := f.git(repo, "stash", "list"); stashList != "" {
		t.Fatalf("expected autostash to drop cleanly, got stash list: %q", stashList)
	}
	f.assertState(repo, model.OpNone)

	// When the autostash collides with an incoming upstream change, Pull reports conflicts and keeps the stash.
	conflictTarget := f.commit(remote, "base.txt", "remote conflicting base")
	f.git(remote, "push", "origin", "main")
	conflictRes, err := f.service.Pull(t.Context(), repo, model.PullRebase)
	if err == nil || !conflictRes.HasConflicts || !slices.Equal(conflictRes.ConflictFiles, []string{"base.txt"}) {
		t.Fatalf("conflicting autostash pull = %+v, err = %v", conflictRes, err)
	}
	if f.head(repo) != conflictTarget {
		t.Fatalf("head after autostash conflict = %s, want %s", f.head(repo), conflictTarget)
	}
	if stashList := f.git(repo, "stash", "list"); stashList == "" {
		t.Fatal("expected conflicting autostash to be preserved in git stash list")
	}
}

func TestPullRebasePreservesStagedChanges(t *testing.T) {
	t.Parallel()

	t.Run("fast-forward and same-file non-conflicting merge", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo, remote := f.remotePair()

		f.write(remote, "tracked.txt", "line1\nline2\nline3\nline4\nline5")
		f.write(remote, "del.txt", "to delete")
		f.write(remote, "ren.txt", "to rename")
		f.write(remote, "partial.txt", "p1\np2\np3")
		f.write(remote, "other.txt", "other base")
		f.git(remote, "add", ".")
		f.git(remote, "commit", "-m", "seed tracked files")
		f.git(remote, "push", "origin", "main")
		if _, err := f.service.Pull(t.Context(), repo, model.PullFFOnly); err != nil {
			t.Fatal(err)
		}

		// Upstream modifies line5 of tracked.txt and adds upstream.txt.
		f.write(remote, "tracked.txt", "line1\nline2\nline3\nline4\nline5_upstream")
		f.write(remote, "upstream.txt", "upstream file")
		f.git(remote, "add", "tracked.txt", "upstream.txt")
		f.git(remote, "commit", "-m", "upstream update")
		target := f.head(remote)
		f.git(remote, "push", "origin", "main")

		// Prepare staged modification (line1 of tracked.txt), staged delete,
		// staged rename, partially staged file (MM), staged new + unstaged edit (AM),
		// unstaged modification, and untracked file.
		f.write(repo, "tracked.txt", "line1_staged\nline2\nline3\nline4\nline5")
		f.git(repo, "add", "tracked.txt")
		f.git(repo, "rm", "-q", "del.txt")
		f.git(repo, "mv", "ren.txt", "ren_moved.txt")
		f.write(repo, "partial.txt", "p1_staged\np2\np3")
		f.git(repo, "add", "partial.txt")
		f.write(repo, "partial.txt", "p1_staged\np2\np3_unstaged")
		f.write(repo, "new_am.txt", "new_staged")
		f.git(repo, "add", "new_am.txt")
		f.write(repo, "new_am.txt", "new_staged\nnew_unstaged")
		f.write(repo, "other.txt", "other unstaged")
		f.write(repo, "untracked.txt", "untracked")

		result, err := f.service.Pull(t.Context(), repo, model.PullRebase)
		if err != nil || !result.FastForward || f.head(repo) != target {
			t.Fatalf("pull --rebase = %+v, err = %v, head = %s, want %s", result, err, f.head(repo), target)
		}
		wantStatus := strings.Join([]string{
			"D  del.txt",
			"AM new_am.txt",
			" M other.txt",
			"MM partial.txt",
			"R  ren.txt -> ren_moved.txt",
			"M  tracked.txt",
			"?? untracked.txt",
		}, "\n")
		if got := f.git(repo, "status", "--porcelain=v1"); got != wantStatus {
			t.Fatalf("status after pull --rebase:\n%s\nwant:\n%s", got, wantStatus)
		}
		if got := f.git(repo, "show", ":tracked.txt"); got != "line1_staged\nline2\nline3\nline4\nline5_upstream" {
			t.Fatalf("staged tracked.txt = %q", got)
		}
		if got := f.git(repo, "show", ":partial.txt"); got != "p1_staged\np2\np3" {
			t.Fatalf("staged partial.txt = %q", got)
		}
		if got := f.git(repo, "show", ":new_am.txt"); got != "new_staged" {
			t.Fatalf("staged new_am.txt = %q", got)
		}
		if got, err := os.ReadFile(filepath.Join(repo, "new_am.txt")); err != nil || string(got) != "new_staged\nnew_unstaged\n" {
			t.Fatalf("worktree new_am.txt = %q, err = %v", got, err)
		}
		if stashList := f.git(repo, "stash", "list"); stashList != "" {
			t.Fatalf("expected clean autostash drop, got: %q", stashList)
		}
	})

	t.Run("local ahead of upstream still preserves staged files", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo, _ := f.remotePair()

		local := f.commit(repo, "local.txt", "local commit")
		f.write(repo, "base.txt", "staged on ahead branch")
		f.git(repo, "add", "base.txt")

		result, err := f.service.Pull(t.Context(), repo, model.PullRebase)
		if err != nil || f.head(repo) != local {
			t.Fatalf("pull --rebase ahead = %+v, err = %v", result, err)
		}
		if got := f.git(repo, "status", "--porcelain=v1"); got != "M  base.txt" {
			t.Fatalf("status after ahead pull --rebase = %q, want %q", got, "M  base.txt")
		}
	})

	t.Run("diverged rebase preserves staged files", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo, remote := f.remotePair()

		upstream := f.commit(remote, "upstream.txt", "upstream")
		f.git(remote, "push", "origin", "main")
		f.commit(repo, "local.txt", "local")
		f.write(repo, "base.txt", "staged during diverged rebase")
		f.git(repo, "add", "base.txt")

		result, err := f.service.Pull(t.Context(), repo, model.PullRebase)
		if err != nil || !slices.Equal(f.parents(repo), []string{upstream}) {
			t.Fatalf("diverged pull --rebase = %+v, err = %v, parents = %v", result, err, f.parents(repo))
		}
		if got := f.git(repo, "status", "--porcelain=v1"); got != "M  base.txt" {
			t.Fatalf("status after diverged pull --rebase = %q, want %q", got, "M  base.txt")
		}
	})

	t.Run("mid-rebase conflict continue skip and abort preserve staged files", func(t *testing.T) {
		t.Parallel()
		for _, action := range []string{"continue", "skip", "abort"} {
			t.Run(action, func(t *testing.T) {
				t.Parallel()
				f := newBranchFixture(t)
				repo, remote := f.remotePair()

				f.write(remote, "staged.txt", "s0")
				f.git(remote, "add", "staged.txt")
				f.git(remote, "commit", "-m", "add staged.txt")
				f.git(remote, "push", "origin", "main")
				if _, err := f.service.Pull(t.Context(), repo, model.PullFFOnly); err != nil {
					t.Fatal(err)
				}

				f.commit(remote, "base.txt", "remote conflict")
				f.git(remote, "push", "origin", "main")
				local := f.commit(repo, "base.txt", "local conflict")

				f.write(repo, "staged.txt", "s1_staged")
				f.git(repo, "add", "staged.txt")
				f.write(repo, "staged.txt", "s1_staged\ns2_unstaged")

				result, err := f.service.Pull(t.Context(), repo, model.PullRebase)
				assertConflict(t, result, err, "base.txt")
				f.assertState(repo, model.OpRebase, "base.txt")

				switch action {
				case "continue":
					f.write(repo, "base.txt", "resolved")
					f.git(repo, "add", "base.txt")
					if _, err := f.service.ContinueOperation(t.Context(), repo); err != nil {
						t.Fatalf("continue rebase: %v", err)
					}
				case "skip":
					if _, err := f.service.SkipOperation(t.Context(), repo); err != nil {
						t.Fatalf("skip rebase: %v", err)
					}
				case "abort":
					if err := f.service.AbortOperation(t.Context(), repo); err != nil || f.head(repo) != local {
						t.Fatalf("abort rebase: %v, head=%s want=%s", err, f.head(repo), local)
					}
				}
				f.assertState(repo, model.OpNone)
				if got := f.git(repo, "status", "--porcelain=v1"); got != "MM staged.txt" {
					t.Fatalf("status after rebase %s = %q, want %q", action, got, "MM staged.txt")
				}
				if got := f.git(repo, "show", ":staged.txt"); got != "s1_staged" {
					t.Fatalf("staged staged.txt after %s = %q", action, got)
				}
			})
		}
	})

	t.Run("direct rebase with rebase.autoStash preserves staged files", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo := f.repo()

		f.git(repo, "config", "rebase.autoStash", "true")
		f.git(repo, "switch", "-c", "topic")
		f.commit(repo, "topic.txt", "topic")
		f.git(repo, "switch", "main")
		onto := f.commit(repo, "main.txt", "main")
		f.git(repo, "switch", "topic")

		f.write(repo, "base.txt", "staged on topic")
		f.git(repo, "add", "base.txt")

		result, err := f.service.Rebase(t.Context(), repo, "main")
		if err != nil || !slices.Equal(f.parents(repo), []string{onto}) {
			t.Fatalf("rebase = %+v, err = %v", result, err)
		}
		if got := f.git(repo, "status", "--porcelain=v1"); got != "M  base.txt" {
			t.Fatalf("status after rebase = %q, want %q", got, "M  base.txt")
		}
	})

	t.Run("sparse-checkout keeps skip-worktree bits intact", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		_, remote := f.remotePair()

		if err := os.MkdirAll(filepath.Join(remote, "dir1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(remote, "dir2"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.write(remote, "dir1/a.txt", "d1")
		f.write(remote, "dir2/b.txt", "d2")
		f.git(remote, "add", ".")
		f.git(remote, "commit", "-m", "seed dirs")
		f.git(remote, "push", "origin", "main")

		bare := f.git(remote, "remote", "get-url", "origin")
		sparse := t.TempDir()
		f.git(sparse, "clone", "--no-checkout", "-c", "core.autocrlf=false", "--template=", bare, ".")
		f.configure(sparse)
		f.git(sparse, "sparse-checkout", "set", "dir1")
		f.git(sparse, "checkout", "-q", "main")

		f.write(remote, "dir1/up.txt", "d1 up")
		f.write(remote, "dir2/b.txt", "d2 up")
		f.git(remote, "add", ".")
		f.git(remote, "commit", "-m", "upstream dirs")
		f.git(remote, "push", "origin", "main")

		f.write(sparse, "dir1/a.txt", "d1 staged")
		f.git(sparse, "add", "dir1/a.txt")

		if _, err := f.service.Pull(t.Context(), sparse, model.PullRebase); err != nil {
			t.Fatalf("sparse pull --rebase: %v", err)
		}
		if got := f.git(sparse, "status", "--porcelain=v1"); got != "M  dir1/a.txt" {
			t.Fatalf("sparse status = %q, want %q", got, "M  dir1/a.txt")
		}
		if got := f.git(sparse, "ls-files", "-v", "--", "dir2/b.txt"); !strings.HasPrefix(got, "S ") {
			t.Fatalf("expected dir2/b.txt to keep skip-worktree flag, got %q", got)
		}
	})

	t.Run("conflicting staged edit still reports conflict and keeps stash", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo, remote := f.remotePair()

		target := f.commit(remote, "base.txt", "remote conflict")
		f.git(remote, "push", "origin", "main")

		f.write(repo, "base.txt", "staged conflict")
		f.git(repo, "add", "base.txt")

		res, err := f.service.Pull(t.Context(), repo, model.PullRebase)
		if err == nil || !res.HasConflicts || !slices.Equal(res.ConflictFiles, []string{"base.txt"}) {
			t.Fatalf("conflicting staged pull = %+v, err = %v", res, err)
		}
		if f.head(repo) != target {
			t.Fatalf("head = %s, want %s", f.head(repo), target)
		}
		if stashList := f.git(repo, "stash", "list"); stashList == "" {
			t.Fatal("expected conflicting autostash to be preserved in stash list")
		}
	})

	t.Run("disjoint fallback restores non-overlapping staged paths", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		repo, remote := f.remotePair()

		f.write(remote, "a.txt", "a0")
		f.write(remote, "b.txt", "b1\nb2\nb3\nb4\nb5")
		f.write(remote, "del.txt", "del")
		f.git(remote, "add", ".")
		f.git(remote, "commit", "-m", "seed")
		f.git(remote, "push", "origin", "main")
		if _, err := f.service.Pull(t.Context(), repo, model.PullFFOnly); err != nil {
			t.Fatal(err)
		}

		f.write(remote, "b.txt", "b1\nb2\nb3\nb4\nb5_up")
		f.git(remote, "add", "b.txt")
		f.git(remote, "commit", "-m", "up b")
		f.git(remote, "push", "origin", "main")

		f.write(repo, "a.txt", "a_staged")
		f.write(repo, "b.txt", "b1_staged\nb2\nb3\nb4\nb5")
		f.git(repo, "add", "a.txt", "b.txt")
		f.git(repo, "rm", "-q", "del.txt")
		f.write(repo, "am.txt", "am_staged")
		f.git(repo, "add", "am.txt")
		f.write(repo, "am.txt", "am_staged\nam_unstaged")

		staged := f.service.captureStagedIndex(t.Context(), repo)
		if !staged.valid() {
			t.Fatal("expected valid staged snapshot")
		}
		// Run raw git pull --rebase --autostash to leave index unstaged, then exercise fallback directly.
		f.git(repo, "-c", "core.editor=true", "pull", "--rebase", "--autostash")
		newHeadTree, err := f.service.readTree(t.Context(), repo, "HEAD^{tree}")
		if err != nil {
			t.Fatal(err)
		}
		f.service.restoreDisjointStagedIndex(t.Context(), repo, staged, newHeadTree)

		wantStatus := strings.Join([]string{
			"M  a.txt",
			"AM am.txt",
			" M b.txt",
			"D  del.txt",
		}, "\n")
		if got := f.git(repo, "status", "--porcelain=v1"); got != wantStatus {
			t.Fatalf("fallback status:\n%s\nwant:\n%s", got, wantStatus)
		}
	})
}

func TestPullReportsConflicts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		strategy model.PullStrategy
		kind     model.RepoOperationKind
	}{
		{model.PullRebase, model.OpRebase},
		{model.PullMerge, model.OpMerge},
	} {
		t.Run(string(tc.strategy), func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			repo, remote := f.remotePair()
			f.commit(remote, "base.txt", "remote side")
			f.git(remote, "push", "origin", "main")
			local := f.commit(repo, "base.txt", "local side")
			result, err := f.service.Pull(t.Context(), repo, tc.strategy)
			assertConflict(t, result, err, "base.txt")
			f.assertState(repo, tc.kind, "base.txt")
			if err := f.service.AbortOperation(t.Context(), repo); err != nil || f.head(repo) != local {
				t.Fatalf("abort pull = %v", err)
			}
			f.assertState(repo, model.OpNone)
		})
	}
}

func TestMergeCleanAndNoFF(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	base := f.head(repo)
	f.git(repo, "switch", "-c", "topic")
	topic := f.commit(repo, "topic.txt", "topic")
	f.git(repo, "switch", "main")
	result, err := f.service.Merge(t.Context(), repo, "topic", false)
	if err != nil || !result.FastForward || f.head(repo) != topic {
		t.Fatalf("linear merge = %+v, err = %v", result, err)
	}
	f.git(repo, "switch", "-c", "forced", base)
	result, err = f.service.Merge(t.Context(), repo, "topic", true)
	if err != nil || result.FastForward || !slices.Equal(f.parents(repo), []string{base, topic}) {
		t.Fatalf("no-ff merge = %+v, err = %v", result, err)
	}
}

func TestMergeAndFastForwardProtectIgnoredFiles(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	f.commit(repo, ".gitignore", "ignored.txt\n")
	base := f.head(repo)

	f.git(repo, "switch", "-c", "topic")
	f.write(repo, "ignored.txt", "from topic\n")
	f.git(repo, "add", "-f", "ignored.txt")
	f.git(repo, "commit", "-m", "Add ignored file")

	f.git(repo, "switch", "main")
	f.write(repo, "ignored.txt", "local secret")

	// Git's --no-overwrite-ignore protects fast-forward merges (unpack_trees); upstream merge-ort ignores it for 3-way --no-ff merges.
	for _, tc := range []struct {
		name string
		run  func() (model.BranchOpResult, error)
	}{
		{"fast-forward", func() (model.BranchOpResult, error) { return f.service.FastForward(t.Context(), repo, "topic") }},
		{"merge-default", func() (model.BranchOpResult, error) { return f.service.Merge(t.Context(), repo, "topic", false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.run(); err == nil {
				t.Fatalf("%s overwrote untracked ignored file", tc.name)
			}
			if got := f.head(repo); got != base {
				t.Fatalf("%s moved HEAD to %s, want %s", tc.name, got, base)
			}
			data, err := os.ReadFile(filepath.Join(repo, "ignored.txt"))
			if err != nil || string(data) != "local secret\n" {
				t.Fatalf("%s altered ignored file: %q, %v", tc.name, string(data), err)
			}
		})
	}
}

func TestMergeConflictInLinkedWorktree(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	name := "file\twith\nwhitespace"
	if runtime.GOOS == "windows" {
		name = "file with whitespace"
	}
	f.commit(repo, name, "shared")
	worktree := filepath.Join(t.TempDir(), "linked tree")
	f.git(repo, "worktree", "add", "-b", "topic", worktree)
	topic := f.commit(worktree, name, "topic side")
	main := f.commit(repo, name, "main side")
	result, err := f.service.Merge(t.Context(), worktree, "main", false)
	assertConflict(t, result, err, name)
	if ev := f.takeEvent(); ev.RepoPath != worktree || ev.Err == nil {
		t.Fatalf("conflict event = %+v", ev)
	}
	f.assertState(worktree, model.OpMerge, name)
	f.assertState(repo, model.OpNone)
	if err := f.service.AbortOperation(t.Context(), worktree); err != nil || f.head(worktree) != topic {
		t.Fatalf("merge abort = %v", err)
	}
	f.assertState(worktree, model.OpNone)
	result, err = f.service.Merge(t.Context(), worktree, "main", false)
	assertConflict(t, result, err, name)
	result, err = f.service.ContinueOperation(t.Context(), worktree)
	assertConflict(t, result, err, name)
	f.write(worktree, name, "resolved")
	f.git(worktree, "add", "--", name)
	f.assertState(worktree, model.OpMerge)
	if result, err := f.service.ContinueOperation(t.Context(), worktree); err != nil || result.HasConflicts ||
		!slices.Equal(f.parents(worktree), []string{topic, main}) {
		t.Fatalf("merge continue = %+v, err = %v", result, err)
	}
	f.assertState(worktree, model.OpNone)
}

func TestRebaseClean(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	f.git(repo, "switch", "-c", "topic")
	topic := f.commit(repo, "topic.txt", "topic")
	f.git(repo, "switch", "main")
	main := f.commit(repo, "main.txt", "main")
	f.git(repo, "switch", "topic")
	result, err := f.service.Rebase(t.Context(), repo, "main")
	if err != nil || result.HasConflicts || result.FastForward || f.head(repo) == topic ||
		!slices.Equal(f.parents(repo), []string{main}) || f.git(repo, "log", "-1", "--format=%s") != "topic" {
		t.Fatalf("clean rebase = %+v, err = %v", result, err)
	}
	f.assertState(repo, model.OpNone)
}

func TestRebaseConflictAbortAndContinue(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	f.git(repo, "switch", "-c", "topic")
	topic := f.commit(repo, "base.txt", "topic side")
	f.git(repo, "switch", "main")
	main := f.commit(repo, "base.txt", "main side")
	f.git(repo, "switch", "topic")
	result, err := f.service.Rebase(t.Context(), repo, "main")
	assertConflict(t, result, err, "base.txt")
	f.assertState(repo, model.OpRebase, "base.txt")
	if err := f.service.AbortOperation(t.Context(), repo); err != nil || f.head(repo) != topic {
		t.Fatalf("rebase abort = %v", err)
	}
	f.assertState(repo, model.OpNone)
	f.git(repo, "config", "rebase.backend", "apply")
	result, err = f.service.Rebase(t.Context(), repo, "main")
	assertConflict(t, result, err, "base.txt")
	f.assertState(repo, model.OpRebase, "base.txt")
	if err := f.service.AbortOperation(t.Context(), repo); err != nil {
		t.Fatalf("apply backend abort = %v", err)
	}
	f.git(repo, "config", "rebase.backend", "merge")
	result, err = f.service.Rebase(t.Context(), repo, "main")
	assertConflict(t, result, err, "base.txt")
	f.write(repo, "base.txt", "resolved")
	f.git(repo, "add", "base.txt")
	f.assertState(repo, model.OpRebase)
	f.git(repo, "config", "core.editor", "false")
	if result, err := f.service.ContinueOperation(t.Context(), repo); err != nil || result.HasConflicts ||
		!slices.Equal(f.parents(repo), []string{main}) || f.git(repo, "branch", "--show-current") != "topic" {
		t.Fatalf("rebase continue = %+v, err = %v", result, err)
	}
	f.assertState(repo, model.OpNone)
}

func TestRejectInvalidBranchOperations(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	head := f.head(repo)
	for _, ref := range []string{"-flag", "--abort", "\x00", "", "  "} {
		if _, err := f.service.Switch(t.Context(), repo, ref); err == nil {
			t.Errorf("switch accepted %q", ref)
		}
		if _, err := f.service.Merge(t.Context(), repo, ref, false); err == nil {
			t.Errorf("merge accepted %q", ref)
		}
		if _, err := f.service.Rebase(t.Context(), repo, ref); err == nil {
			t.Errorf("rebase accepted %q", ref)
		}
		if ref != "" {
			if _, err := f.service.FastForward(t.Context(), repo, ref); err == nil {
				t.Errorf("fast-forward accepted %q", ref)
			}
		}
	}
	if _, err := f.service.Pull(t.Context(), repo, "--rebase"); err == nil {
		t.Error("pull accepted an invalid strategy")
	}
	if err := f.service.AbortOperation(t.Context(), repo); err == nil {
		t.Error("abort accepted an idle repository")
	}
	if _, err := f.service.ContinueOperation(t.Context(), repo); err == nil {
		t.Error("continue accepted an idle repository")
	}
	if f.head(repo) != head || f.git(repo, "status", "--porcelain") != "" {
		t.Fatal("invalid operations modified the repository")
	}
	select {
	case event := <-f.events:
		t.Fatalf("invalid operation published a mutation event: %+v", event)
	default:
	}
}

func TestCreateRenameDeleteBranch(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	tip := f.commit(repo, "later.txt", "later")
	if _, err := f.service.CreateBranch(ctx, repo, "topic/original", base, false); err != nil {
		t.Fatal(err)
	}
	if f.head(repo) != tip || f.git(repo, "rev-parse", "topic/original") != base {
		t.Fatal("create without checkout moved HEAD or used the wrong start point")
	}
	if _, err := f.service.RenameBranch(ctx, repo, "refs/heads/topic/original", "topic/renamed"); err != nil {
		t.Fatal(err)
	}
	if result, err := f.service.DeleteBranch(ctx, repo, "topic/renamed", false, ""); err != nil ||
		!strings.Contains(result.Output, "topic/renamed") {
		t.Fatalf("delete merged branch = %+v, %v", result, err)
	}
	f.git(repo, "switch", "--detach", base)
	if _, err := f.service.CreateBranch(ctx, repo, "work", "", true); err != nil {
		t.Fatal(err)
	}
	if f.git(repo, "branch", "--show-current") != "work" || f.head(repo) != base {
		t.Fatal("create with checkout failed from detached HEAD")
	}
	unmerged := f.commit(repo, "new.txt", "new")
	if _, err := f.service.DeleteBranch(ctx, repo, "work", true, ""); err == nil ||
		!strings.Contains(err.Error(), "currently checked-out branch") {
		t.Fatalf("force delete current branch = %v", err)
	}
	f.git(repo, "switch", "main")
	linked := t.TempDir()
	f.git(repo, "worktree", "add", linked, "work")
	if _, err := f.service.DeleteBranch(ctx, repo, "work", false, ""); err == nil || errors.Is(err, ErrBranchNotMerged) {
		t.Fatalf("delete branch checked out in linked worktree = %v", err)
	}
	f.git(repo, "worktree", "remove", linked)
	if _, err := f.service.DeleteBranch(ctx, repo, "work", false, ""); !errors.Is(err, ErrBranchNotMerged) {
		t.Fatalf("delete unmerged branch = %v, want ErrBranchNotMerged", err)
	}
	if f.git(repo, "rev-parse", "work") != unmerged {
		t.Fatal("failed delete moved unmerged branch")
	}
	if _, err := f.service.DeleteBranch(ctx, repo, "work", true, ""); err != nil {
		t.Fatal(err)
	}
	if f.git(repo, "branch", "--list", "work", "topic/*") != "" {
		t.Fatal("deleted or renamed branch still exists")
	}
}

func TestMatchingRemoteBranch(t *testing.T) {
	t.Parallel()
	branches := []model.BranchInfo{
		{Name: "origin/feat/a", FullRef: "refs/remotes/origin/feat/a", IsRemote: true},
		{Name: "upstream/feat/b", FullRef: "refs/remotes/upstream/feat/b", IsRemote: true},
		{Name: "origin/main", FullRef: "refs/remotes/origin/main", IsRemote: true},
	}
	cases := []struct {
		name   string
		target model.BranchInfo
		want   string
	}{
		{
			name:   "matching remote upstream",
			target: model.BranchInfo{Name: "feat/a", UpstreamRef: "refs/remotes/origin/feat/a"},
			want:   "refs/remotes/origin/feat/a",
		},
		{
			name:   "untracked local matches origin branch",
			target: model.BranchInfo{Name: "feat/a"},
			want:   "refs/remotes/origin/feat/a",
		},
		{
			name:   "untracked local matches sole non-origin remote",
			target: model.BranchInfo{Name: "feat/b"},
			want:   "refs/remotes/upstream/feat/b",
		},
		{
			name:   "feature tracking origin/main does not match origin/main",
			target: model.BranchInfo{Name: "feat/from-main", UpstreamRef: "refs/remotes/origin/main"},
			want:   "",
		},
		{
			name:   "local upstream ignored when no remote branch exists",
			target: model.BranchInfo{Name: "local-only", UpstreamRef: "refs/heads/main"},
			want:   "",
		},
	}
	for _, tc := range cases {
		if got := MatchingRemoteBranch(tc.target, branches, "origin"); got != tc.want {
			t.Errorf("%s: MatchingRemoteBranch = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDeleteBranchWithRemote(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx := t.Context()
	repo, upstream := f.remotePair()
	origin := f.git(upstream, "remote", "get-url", "origin")

	// 1. Merged branch with remote: both local and remote deleted.
	f.git(repo, "switch", "-c", "feat/merged")
	f.git(repo, "push", "-u", "origin", "feat/merged")
	f.git(repo, "switch", "main")
	if _, err := f.service.DeleteBranch(ctx, repo, "feat/merged", false, "refs/remotes/origin/feat/merged"); err != nil {
		t.Fatalf("delete merged local+remote: %v", err)
	}
	if got := f.git(repo, "branch", "--list", "feat/merged"); got != "" {
		t.Fatalf("local branch survived: %q", got)
	}
	if got := f.git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/merged"); got != "" {
		t.Fatalf("remote branch survived: %q", got)
	}

	// 2. Unmerged branch with unpushed commit: safe delete fails with ErrBranchNotMerged and leaves remote intact; force deletes both.
	f.git(repo, "switch", "-c", "feat/unmerged")
	f.git(repo, "push", "-u", "origin", "feat/unmerged")
	f.commit(repo, "unmerged.txt", "work")
	f.git(repo, "switch", "main")
	if _, err := f.service.DeleteBranch(ctx, repo, "feat/unmerged", false, "refs/remotes/origin/feat/unmerged"); !errors.Is(err, ErrBranchNotMerged) {
		t.Fatalf("safe delete unmerged with remote = %v, want ErrBranchNotMerged", err)
	}
	if got := f.git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/unmerged"); got != "feat/unmerged" {
		t.Fatalf("remote deleted despite local ErrBranchNotMerged: %q", got)
	}
	if _, err := f.service.DeleteBranch(ctx, repo, "feat/unmerged", true, "refs/remotes/origin/feat/unmerged"); err != nil {
		t.Fatalf("force delete unmerged with remote: %v", err)
	}
	if got := f.git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/unmerged"); got != "" {
		t.Fatalf("remote survived force delete: %q", got)
	}

	// 3. Partial failure (local deleted, remote unreachable) reports partial failure and retry completes remote delete.
	f.git(repo, "switch", "-c", "feat/retry")
	f.git(repo, "push", "-u", "origin", "feat/retry")
	f.git(repo, "switch", "main")
	f.git(repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	if _, err := f.service.DeleteBranch(ctx, repo, "feat/retry", false, "refs/remotes/origin/feat/retry"); err == nil || !strings.Contains(err.Error(), "deleted locally") {
		t.Fatalf("partial remote failure = %v, want deleted locally error", err)
	}
	if got := f.git(repo, "branch", "--list", "feat/retry"); got != "" {
		t.Fatalf("local branch still exists after partial failure: %q", got)
	}
	f.git(repo, "remote", "set-url", "origin", origin)
	if _, err := f.service.DeleteBranch(ctx, repo, "feat/retry", false, "refs/remotes/origin/feat/retry"); err != nil {
		t.Fatalf("retry remote branch deletion: %v", err)
	}
	if got := f.git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/retry"); got != "" {
		t.Fatalf("remote branch survived retry: %q", got)
	}
}

func TestPushBranch(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx := t.Context()
	repo, upstream := f.remotePair()
	origin := f.git(upstream, "remote", "get-url", "origin")
	f.git(repo, "switch", "-c", "feature")
	tip := f.commit(repo, "feature.txt", "feature")
	if _, err := f.service.PushBranch(ctx, repo, "feature"); err != nil {
		t.Fatal(err)
	}
	if f.git(origin, "rev-parse", "refs/heads/feature") != tip ||
		f.git(repo, "rev-parse", "--abbrev-ref", "feature@{u}") != "origin/feature" {
		t.Fatal("push did not publish branch and set its upstream")
	}
	release := t.TempDir()
	f.git(release, "init", "--bare", "--template=")
	f.git(repo, "remote", "add", "publishing", release)
	f.git(repo, "push", "-u", "publishing", "feature:review")
	tip = f.commit(repo, "update.txt", "update")
	if _, err := f.service.PushBranch(ctx, repo, "refs/heads/feature"); err != nil {
		t.Fatal(err)
	}
	if f.git(release, "rev-parse", "refs/heads/review") != tip ||
		f.git(repo, "rev-parse", "--abbrev-ref", "feature@{u}") != "publishing/review" {
		t.Fatal("push did not preserve configured upstream")
	}
}

func TestCreateTag(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	tip := f.commit(repo, "feature.txt", "feature")
	f.git(repo, "config", "tag.gpgSign", "true")
	if _, err := f.service.CreateTag(ctx, repo, "lightweight", "", ""); err != nil {
		t.Fatal(err)
	}
	f.git(repo, "config", "tag.gpgSign", "false")
	if _, err := f.service.CreateTag(ctx, repo, "annotated", base, "--release notes"); err != nil {
		t.Fatal(err)
	}
	if f.git(repo, "rev-parse", "refs/tags/lightweight") != tip ||
		f.git(repo, "rev-parse", "refs/tags/annotated^{commit}") != base ||
		f.git(repo, "cat-file", "-t", "refs/tags/annotated") != "tag" ||
		f.git(repo, "tag", "--list", "--format=%(contents:subject)", "annotated") != "--release notes" {
		t.Fatal("tags have incorrect targets, type, or annotation")
	}
}

func TestCherryPickAndRevert(t *testing.T) {
	for _, kind := range []model.RepoOperationKind{model.OpCherryPick, model.OpRevert} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			ctx, repo := t.Context(), f.repo()
			base := f.head(repo)
			changed := f.commit(repo, "base.txt", "feature")
			f.git(repo, "config", "core.editor", "false")
			run := f.service.Revert
			start, want := changed, "base\n"
			if kind == model.OpCherryPick {
				run = f.service.CherryPick
				start, want = base, "feature\n"
			}
			f.git(repo, "reset", "--hard", start)
			if result, err := run(ctx, repo, changed); err != nil || result.HasConflicts {
				t.Fatalf("clean %s = %+v, %v", kind, result, err)
			}
			content, err := os.ReadFile(filepath.Join(repo, "base.txt"))
			if err != nil || string(content) != want {
				t.Fatalf("clean %s contents = %q, %v, want %q", kind, content, err, want)
			}
			f.assertState(repo, model.OpNone)

			f.git(repo, "reset", "--hard", start)
			conflicting := f.commit(repo, "base.txt", "different")
			result, err := run(ctx, repo, changed)
			assertConflict(t, result, err, "base.txt")
			f.assertState(repo, kind, "base.txt")
			if err := f.service.AbortOperation(ctx, repo); err != nil {
				t.Fatal(err)
			}
			f.assertState(repo, model.OpNone)
			if f.head(repo) != conflicting || f.git(repo, "status", "--porcelain") != "" {
				t.Fatal("abort did not restore clean original HEAD")
			}
			result, err = run(ctx, repo, changed)
			assertConflict(t, result, err, "base.txt")
			f.write(repo, "base.txt", "resolved")
			f.git(repo, "add", "--", "base.txt")
			f.assertState(repo, kind)
			if result, err := f.service.ContinueOperation(ctx, repo); err != nil || result.HasConflicts {
				t.Fatalf("continue %s = %+v, %v", kind, result, err)
			}
			f.assertState(repo, model.OpNone)
			if f.head(repo) == conflicting || f.git(repo, "status", "--porcelain") != "" {
				t.Fatal("continue did not commit the resolution")
			}
		})
	}
}

func TestResetModes(t *testing.T) {
	for _, tc := range []struct {
		mode   model.ResetMode
		status string
	}{
		{model.ResetSoft, "A  added.txt"},
		{model.ResetMixed, "?? added.txt"},
		{model.ResetHard, ""},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			ctx, repo := t.Context(), f.repo()
			base := f.head(repo)
			f.commit(repo, "added.txt", "added")
			if _, err := f.service.Reset(ctx, repo, base, tc.mode); err != nil {
				t.Fatal(err)
			}
			if f.head(repo) != base || f.git(repo, "status", "--porcelain") != tc.status {
				t.Fatalf("reset %s produced the wrong HEAD or worktree/index status", tc.mode)
			}
		})
	}
}

func TestMergeBranchInto(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	f.git(repo, "branch", "target")
	f.git(repo, "switch", "-c", "source")
	tip := f.commit(repo, "source.txt", "source")
	f.git(repo, "switch", "main")
	f.write(repo, "untracked.txt", "keep")
	if _, err := f.service.MergeBranchInto(ctx, repo, "source", "target", true); !errors.Is(err, ErrDirtyWorkingTree) {
		t.Fatalf("merge with untracked files = %v", err)
	}
	if f.git(repo, "branch", "--show-current") != "main" || f.git(repo, "rev-parse", "target") != base {
		t.Fatal("dirty cross-branch merge changed the checkout or target")
	}
	if err := os.Remove(filepath.Join(repo, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	result, err := f.service.MergeBranchInto(ctx, repo, "refs/heads/source", "refs/heads/target", true)
	if err != nil || result.FastForward || f.git(repo, "branch", "--show-current") != "target" ||
		!slices.Equal(f.parents(repo), []string{base, tip}) {
		t.Fatalf("cross-branch merge = %+v, %v", result, err)
	}
}

func TestRebaseBranchOnto(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	f.git(repo, "switch", "-c", "source")
	source := f.commit(repo, "source.txt", "source")
	f.git(repo, "switch", "main")
	f.git(repo, "switch", "-c", "onto")
	onto := f.commit(repo, "onto.txt", "onto")
	f.git(repo, "switch", "main")
	f.write(repo, "base.txt", "keep staged")
	f.git(repo, "add", "--", "base.txt")
	if _, err := f.service.RebaseBranchOnto(ctx, repo, "source", "onto"); !errors.Is(err, ErrDirtyWorkingTree) {
		t.Fatalf("rebase with staged changes = %v", err)
	}
	if f.git(repo, "branch", "--show-current") != "main" || f.git(repo, "rev-parse", "source") != source {
		t.Fatal("dirty cross-branch rebase changed checkout or source")
	}
	f.git(repo, "reset", "--hard", "HEAD")
	result, err := f.service.RebaseBranchOnto(ctx, repo, "source", "refs/heads/onto")
	if err != nil || result.HasConflicts || f.git(repo, "branch", "--show-current") != "source" ||
		f.head(repo) == source || !slices.Equal(f.parents(repo), []string{onto}) ||
		f.git(repo, "show", "HEAD:source.txt") != "source" {
		t.Fatalf("cross-branch rebase = %+v, %v", result, err)
	}
}

func TestFastForwardBranchTo(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	base := f.head(repo)
	f.git(repo, "branch", "target")
	f.git(repo, "branch", "linked")
	f.git(repo, "switch", "-c", "source")
	tip := f.commit(repo, "source.txt", "source")
	f.git(repo, "switch", "main")
	linked := t.TempDir()
	f.git(repo, "worktree", "add", linked, "linked")
	if _, err := f.service.FastForwardBranchTo(ctx, repo, "linked", tip); err == nil || f.head(linked) != base {
		t.Fatalf("fast-forward of branch checked out in linked worktree = %v", err)
	}

	f.write(repo, "base.txt", "staged")
	f.git(repo, "add", "--", "base.txt")
	f.write(repo, "base.txt", "unstaged")
	f.write(repo, "untracked.txt", "untracked")
	status := f.git(repo, "status", "--porcelain")
	result, err := f.service.FastForwardBranchTo(ctx, repo, "target", "source")
	if err != nil || !result.FastForward || f.git(repo, "rev-parse", "target") != tip ||
		f.head(repo) != base || f.git(repo, "branch", "--show-current") != "main" ||
		f.git(repo, "status", "--porcelain") != status {
		t.Fatalf("in-place fast-forward = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "source.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("in-place fast-forward touched the worktree: %v", err)
	}
	if _, err := f.service.FastForwardBranchTo(ctx, repo, "target", base); err == nil ||
		f.git(repo, "rev-parse", "target") != tip {
		t.Fatalf("in-place non-fast-forward = %v", err)
	}
	if _, err := f.service.FastForwardBranchTo(ctx, repo, "missing", tip); err == nil {
		t.Fatal("fast-forward created a missing target branch")
	}
	result, err = f.service.FastForwardBranchTo(ctx, repo, "main", tip)
	if err != nil || !result.FastForward || f.head(repo) != tip || f.git(repo, "show", "HEAD:source.txt") != "source" ||
		f.git(repo, "status", "--porcelain") != status {
		t.Fatalf("checked-out fast-forward = %+v, %v", result, err)
	}
}

func TestExtendedOperationsRejectInvalidInputs(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx, repo := t.Context(), f.repo()
	head := f.head(repo)
	operations := []func(context.Context, string, string) (model.BranchOpResult, error){
		f.service.PushBranch,
		f.service.CherryPick,
		f.service.Revert,
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.CreateBranch(ctx, repo, ref, "", true)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.RenameBranch(ctx, repo, "main", ref)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.DeleteBranch(ctx, repo, ref, true, "")
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.CreateTag(ctx, repo, ref, "", "")
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.Reset(ctx, repo, ref, model.ResetHard)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.MergeBranchInto(ctx, repo, ref, "main", false)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.MergeBranchInto(ctx, repo, "main", ref, false)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.RebaseBranchOnto(ctx, repo, "main", ref)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.RebaseBranchOnto(ctx, repo, ref, "main")
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.FastForwardBranchTo(ctx, repo, "main", ref)
		},
		func(ctx context.Context, repo, ref string) (model.BranchOpResult, error) {
			return f.service.FastForwardBranchTo(ctx, repo, ref, "main")
		},
	}
	for _, ref := range []string{"", "--help", "-", " ", "\x00"} {
		for i, op := range operations {
			if _, err := op(ctx, repo, ref); err == nil {
				t.Errorf("operation %d accepted %q", i, ref)
			}
		}
	}
	if _, err := f.service.CreateBranch(ctx, repo, "bad-start", "--force", false); err == nil {
		t.Error("create branch accepted a start-point option")
	}
	if _, err := f.service.CreateTag(ctx, repo, "bad-target", "--force", ""); err == nil {
		t.Error("create tag accepted a target option")
	}
	if _, err := f.service.Reset(ctx, repo, head, "keep"); err == nil {
		t.Error("reset accepted unrecognized mode")
	}
	if f.head(repo) != head || f.git(repo, "status", "--porcelain") != "" ||
		f.git(repo, "for-each-ref", "--format=%(refname)") != "refs/heads/main" {
		t.Fatal("invalid operations changed the repository")
	}
}

type branchFixture struct {
	t       *testing.T
	runner  *gitexec.Runner
	service *Service
	events  <-chan model.Event
}

func TestPushAndDeleteTags(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo, upstream := f.remotePair()
	ctx := t.Context()
	f.git(repo, "tag", "--no-sign", "release/v1")
	f.git(repo, "tag", "-a", "--no-sign", "v2", "-m", "second release")
	f.git(repo, "branch", "release/v1")
	f.git(repo, "config", "push.followTags", "true")
	remoteTags := func() string { return f.git(upstream, "ls-remote", "--refs", "--tags", "origin") }

	result, err := f.service.PushTag(ctx, repo, "release/v1")
	if err != nil || result.Operation != "push-tag" || result.Target != "release/v1" ||
		remoteTags() != f.head(repo)+"\trefs/tags/release/v1" {
		t.Fatalf("push single tag = %+v, err = %v, remote = %q", result, err, remoteTags())
	}
	result, err = f.service.PushAllTags(ctx, repo)
	if err != nil || result.Operation != "push-all-tags" || !strings.Contains(remoteTags(), "\trefs/tags/v2") {
		t.Fatalf("push all tags = %+v, err = %v, remote = %q", result, err, remoteTags())
	}
	if _, err := f.service.DeleteTag(ctx, repo, "release/v1", false); err != nil ||
		f.git(repo, "tag", "--list") != "v2" || !strings.Contains(remoteTags(), "\trefs/tags/release/v1") {
		t.Fatalf("delete local tag: %v, remote = %q", err, remoteTags())
	}
	if _, err := f.service.DeleteTag(ctx, repo, "v2", true); err != nil ||
		f.git(repo, "tag", "--list") != "" || remoteTags() != f.head(repo)+"\trefs/tags/release/v1" {
		t.Fatalf("delete local and remote tag: %v, remote = %q", err, remoteTags())
	}
	if _, err := f.service.DeleteTag(ctx, repo, "release/v1", true); err != nil || remoteTags() != "" {
		t.Fatalf("retry deletion of already-removed local tag: %v, remote = %q", err, remoteTags())
	}
	for i := 0; i < 5; i++ {
		if event := f.takeEvent(); event.Type != model.EventBranchOperationCompleted || event.Err != nil {
			t.Errorf("operation %d event = %+v", i, event)
		}
	}
}

func TestTagOperationsRejectInvalidNames(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo, _ := f.remotePair()
	ctx := t.Context()
	f.git(repo, "tag", "--no-sign", "keep")
	for _, name := range []string{"", "--force", "two words", "line\nbreak", "tab\there", "control\x7f", "no\u00a0space", "one:two", "*"} {
		if _, err := f.service.PushTag(ctx, repo, name); err == nil {
			t.Errorf("push accepted %q", name)
		}
		if _, err := f.service.DeleteTag(ctx, repo, name, true); err == nil {
			t.Errorf("delete accepted %q", name)
		}
	}
	if tags := f.git(repo, "tag", "--list"); tags != "keep" {
		t.Fatalf("local tags = %q", tags)
	}
}

func TestDeleteTagReportsPartialFailure(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	repo := f.repo()
	f.git(repo, "tag", "--no-sign", "local")
	result, err := f.service.DeleteTag(t.Context(), repo, "local", true)
	if err == nil || !strings.Contains(err.Error(), "deleted locally") ||
		!strings.Contains(result.Output, "Deleted tag") || f.git(repo, "tag", "--list") != "" {
		t.Fatalf("delete without origin = %+v, err = %v", result, err)
	}
	if event := f.takeEvent(); event.Err != err {
		t.Fatalf("partial deletion event = %+v", event)
	}
}

func newBranchFixture(t *testing.T) branchFixture {
	t.Helper()
	runner := gitexec.NewRunner(2)
	t.Cleanup(runner.Close)
	bus := eventbus.New()
	events, unsubscribe := bus.Subscribe(32)
	t.Cleanup(unsubscribe)
	return branchFixture{t, runner, NewService(runner, bus), events}
}

func (f branchFixture) git(repo string, args ...string) string {
	f.t.Helper()
	out, err := f.runner.Run(f.t.Context(), repo, args...)
	if err != nil {
		f.t.Fatalf("git %q: %v (%s)", args, err, out)
	}
	return strings.TrimSuffix(out, "\n")
}

func (f branchFixture) configure(repo string) {
	f.t.Helper()
	f.git(repo, "config", "user.name", "Grove Test")
	f.git(repo, "config", "user.email", "grove@example.test")
	f.git(repo, "config", "commit.gpgSign", "false")
	f.git(repo, "config", "core.autocrlf", "false")
	f.git(repo, "config", "rerere.enabled", "false")
}

func (f branchFixture) repo() string {
	f.t.Helper()
	repo := f.t.TempDir()
	f.git(repo, "init", "--initial-branch=main", "--template=")
	f.configure(repo)
	f.commit(repo, "base.txt", "base")
	return repo
}

func (f branchFixture) remotePair() (repo, upstream string) {
	f.t.Helper()
	upstream = f.repo()
	bare := f.t.TempDir()
	f.git(bare, "init", "--bare", "--initial-branch=main", "--template=")
	f.git(upstream, "remote", "add", "origin", bare)
	f.git(upstream, "push", "origin", "main")
	repo = f.t.TempDir()
	f.git(repo, "clone", "-c", "core.autocrlf=false", "--template=", bare, ".")
	f.configure(repo)
	f.git(repo, "config", "pull.ff", "true")
	return repo, upstream
}

func (f branchFixture) commit(repo, name, message string) string {
	f.t.Helper()
	f.write(repo, name, message)
	f.git(repo, "add", "--", name)
	f.git(repo, "commit", "-m", message)
	return f.head(repo)
}

func (f branchFixture) write(repo, name, value string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(value+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f branchFixture) head(repo string) string {
	f.t.Helper()
	return f.git(repo, "rev-parse", "HEAD")
}

func (f branchFixture) parents(repo string) []string {
	f.t.Helper()
	return strings.Fields(f.git(repo, "log", "-1", "--format=%P"))
}

func (f branchFixture) assertState(repo string, kind model.RepoOperationKind, conflicts ...string) {
	f.t.Helper()
	state, err := f.service.OperationState(f.t.Context(), repo)
	if err != nil || state.Kind != kind || state.InProgress != (kind != model.OpNone) ||
		state.HasConflicts != (len(conflicts) > 0) || !slices.Equal(state.ConflictFiles, conflicts) {
		f.t.Fatalf("operation state = %+v, err = %v, want %s with conflicts %v", state, err, kind, conflicts)
	}
}

func (f branchFixture) takeEvent() model.Event {
	f.t.Helper()
	select {
	case event := <-f.events:
		return event
	default:
		f.t.Fatal("expected branch operation event")
		return model.Event{}
	}
}

func assertConflict(t *testing.T, result model.BranchOpResult, err error, name string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "unresolved conflicts") || !result.HasConflicts ||
		!slices.Equal(result.ConflictFiles, []string{name}) {
		t.Fatalf("conflict result = %+v, err = %v, want file %q", result, err, name)
	}
}

func TestParseUnmergedFilesDedup(t *testing.T) {
	t.Parallel()
	if got := parseUnmergedFiles(nil); got != nil {
		t.Fatalf("empty unmerged = %v", got)
	}
	raw := []byte(
		"100644 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 1\tdir/conflict.txt\x00" +
			"100644 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 2\tdir/conflict.txt\x00" +
			"100644 cccccccccccccccccccccccccccccccccccccccc 3\tdir/conflict.txt\x00" +
			"100644 dddddddddddddddddddddddddddddddddddddddd 2\tfile\twith\nwhitespace\x00" +
			"100644 eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee 3\tfile\twith\nwhitespace\x00",
	)
	got := parseUnmergedFiles(raw)
	want := []string{"dir/conflict.txt", "file\twith\nwhitespace"}
	if !slices.Equal(got, want) {
		t.Fatalf("parseUnmergedFiles = %q, want %q", got, want)
	}
}

func TestStashPopConflictAndZeroSubprocessInProgressOperation(t *testing.T) {
	f := newBranchFixture(t)
	ctx := t.Context()
	repo := f.repo()

	// Create a stash pop conflict (unmerged index entries with no MERGE_HEAD).
	f.write(repo, "base.txt", "stashed version")
	f.git(repo, "stash", "push")
	f.commit(repo, "base.txt", "committed version")
	if _, err := f.runner.Run(ctx, repo, "stash", "pop"); err == nil {
		t.Fatal("expected stash pop conflict")
	}
	f.assertState(repo, model.OpNone, "base.txt")

	// Also create a linked worktree in an active merge to test zero-subprocess InProgressOperation.
	f.git(repo, "reset", "--hard", "HEAD")
	linked := filepath.Join(t.TempDir(), "linked")
	f.git(repo, "worktree", "add", "-b", "topic", linked)
	f.commit(linked, "base.txt", "topic edit")
	f.commit(repo, "base.txt", "main edit")
	if _, err := f.service.Merge(ctx, linked, "main", false); err == nil {
		t.Fatal("expected merge conflict in linked worktree")
	}

	// Replace git in PATH with a failing script to prove InProgressOperation spawns zero subprocesses.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	mainState, err := f.service.InProgressOperation(ctx, repo)
	if err != nil || mainState.InProgress || mainState.Kind != model.OpNone {
		t.Fatalf("main InProgressOperation = %+v, err = %v", mainState, err)
	}
	linkedState, err := f.service.InProgressOperation(ctx, linked)
	if err != nil || !linkedState.InProgress || linkedState.Kind != model.OpMerge {
		t.Fatalf("linked InProgressOperation = %+v, err = %v", linkedState, err)
	}
}

func TestResolveConflictAndSkipOperation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newBranchFixture(t)
	repo := f.repo()

	// Set up UU, DU, UD, and DD merge conflicts.
	f.write(repo, "du.txt", "base du")
	f.write(repo, "ud.txt", "base ud")
	f.write(repo, "dd.txt", "base dd")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "-m", "setup")

	f.git(repo, "switch", "-c", "side")
	f.write(repo, "base.txt", "side uu")
	f.write(repo, "du.txt", "side du modified")
	f.git(repo, "rm", "ud.txt")
	f.git(repo, "rm", "dd.txt")
	f.git(repo, "add", "-A")
	f.git(repo, "commit", "-m", "side changes")

	f.git(repo, "switch", "main")
	f.write(repo, "base.txt", "main uu")
	f.git(repo, "rm", "du.txt")
	f.write(repo, "ud.txt", "main ud modified")
	f.git(repo, "rm", "dd.txt")
	f.git(repo, "add", "-A")
	f.git(repo, "commit", "-m", "main changes")

	res, err := f.service.Merge(ctx, repo, "side", false)
	if err == nil || !res.HasConflicts {
		t.Fatalf("expected merge conflict, got res=%+v err=%v", res, err)
	}
	// Reject skip during merge and reject invalid resolution/path.
	if _, err := f.service.SkipOperation(ctx, repo); err == nil {
		t.Fatal("expected SkipOperation to fail during merge")
	}
	if err := f.service.ResolveConflict(ctx, repo, "../escape", model.ConflictOurs); err == nil {
		t.Fatal("expected path traversal rejection")
	}
	if err := f.service.ResolveConflict(ctx, repo, "base.txt", "bogus"); err == nil {
		t.Fatal("expected invalid resolution rejection")
	}

	// Resolve UU with theirs, DU with ours (delete), UD with theirs (delete), DD with mark resolved.
	if err := f.service.ResolveConflict(ctx, repo, "base.txt", model.ConflictTheirs); err != nil {
		t.Fatalf("resolve UU theirs: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "base.txt")); err != nil || string(got) != "side uu\n" {
		t.Fatalf("base.txt after theirs = %q, err = %v", got, err)
	}
	if err := f.service.ResolveConflict(ctx, repo, "du.txt", model.ConflictOurs); err != nil {
		t.Fatalf("resolve DU ours: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "du.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("du.txt should be deleted after ours, stat err = %v", err)
	}
	if err := f.service.ResolveConflict(ctx, repo, "ud.txt", model.ConflictTheirs); err != nil {
		t.Fatalf("resolve UD theirs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "ud.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ud.txt should be deleted after theirs, stat err = %v", err)
	}
	// DD is not unmerged in merge-ort (auto-resolved), check state has no remaining conflicts.
	f.assertState(repo, model.OpMerge)
	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort merge: %v", err)
	}

	// Verify MarkResolved handles both modified and deleted unmerged files.
	if _, err := f.service.Merge(ctx, repo, "side", false); err == nil {
		t.Fatal("expected second merge conflict")
	}
	f.write(repo, "base.txt", "manual fix\n")
	if err := f.service.ResolveConflict(ctx, repo, "base.txt", model.ConflictMarkResolved); err != nil {
		t.Fatalf("mark resolved existing file: %v", err)
	}
	if err := os.Remove(filepath.Join(repo, "du.txt")); err != nil {
		t.Fatal(err)
	}
	if err := f.service.ResolveConflict(ctx, repo, "du.txt", model.ConflictMarkResolved); err != nil {
		t.Fatalf("mark resolved deleted file: %v", err)
	}
	if err := f.service.ResolveConflict(ctx, repo, "ud.txt", model.ConflictOurs); err != nil {
		t.Fatalf("resolve UD ours: %v", err)
	}
	f.assertState(repo, model.OpMerge)
	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort second merge: %v", err)
	}

	// Verify SkipOperation during rebase.
	f.git(repo, "switch", "side")
	res, err = f.service.Rebase(ctx, repo, "main")
	if err == nil || !res.HasConflicts {
		t.Fatalf("expected rebase conflict, got res=%+v err=%v", res, err)
	}
	f.assertState(repo, model.OpRebase, "base.txt", "du.txt", "ud.txt")
	if skipRes, err := f.service.SkipOperation(ctx, repo); err != nil || skipRes.HasConflicts {
		t.Fatalf("skip rebase = %+v, err = %v", skipRes, err)
	}
	f.assertState(repo, model.OpNone)
}

func TestOperationMetadataForMergeRebaseAndStashConflict(t *testing.T) {
	ctx := t.Context()
	f := newBranchFixture(t)
	repo := f.repo()

	f.git(repo, "switch", "-c", "side")
	f.commit(repo, "base.txt", "side version")
	sideFull := strings.TrimSpace(f.git(repo, "rev-parse", "HEAD"))
	sideShort := sideFull[:7]
	sideSubject := strings.TrimSpace(f.git(repo, "log", "-1", "--format=%s", "HEAD"))

	f.git(repo, "switch", "main")
	f.commit(repo, "base.txt", "main version")
	mainFull := strings.TrimSpace(f.git(repo, "rev-parse", "HEAD"))
	mainShort := mainFull[:7]

	// 1. Merge conflict metadata.
	if _, err := f.service.Merge(ctx, repo, "side", false); err == nil {
		t.Fatal("expected merge conflict")
	}
	mergeState, err := f.service.OperationState(ctx, repo)
	if err != nil {
		t.Fatalf("merge OperationState: %v", err)
	}
	if mergeState.Kind != model.OpMerge || !mergeState.InProgress || !mergeState.HasConflicts {
		t.Fatalf("mergeState = %+v", mergeState)
	}
	if mergeState.CurrentSHA != sideShort || mergeState.CurrentSubject != sideSubject {
		t.Fatalf("merge commit meta = (%q, %q), want (%q, %q)", mergeState.CurrentSHA, mergeState.CurrentSubject, sideShort, sideSubject)
	}
	if mergeState.OursLabel != "HEAD (main)" || mergeState.TheirsLabel != sideShort+" (incoming)" {
		t.Fatalf("merge labels = (%q, %q)", mergeState.OursLabel, mergeState.TheirsLabel)
	}
	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort merge: %v", err)
	}

	// 2. Rebase conflict metadata + zero-subprocess InProgressOperation check.
	f.git(repo, "switch", "side")
	if _, err := f.service.Rebase(ctx, repo, "main"); err == nil {
		t.Fatal("expected rebase conflict")
	}
	rebaseState, prog, err := f.service.OperationStateWithProgress(ctx, repo)
	if err != nil {
		t.Fatalf("rebase OperationStateWithProgress: %v", err)
	}
	if rebaseState.Kind != model.OpRebase || !rebaseState.InProgress || !rebaseState.HasConflicts || prog.Step != 1 || prog.Total != 1 {
		t.Fatalf("rebaseState=%+v prog=%+v", rebaseState, prog)
	}
	if rebaseState.HeadName != "side" || rebaseState.OntoSHA != mainShort || rebaseState.CurrentSHA != sideShort || rebaseState.CurrentSubject != sideSubject {
		t.Fatalf("rebase meta = %+v, want head=side onto=%s cur=%s subj=%q", rebaseState, mainShort, sideShort, sideSubject)
	}
	if rebaseState.OursLabel != "HEAD (onto "+mainShort+")" || rebaseState.TheirsLabel != sideShort+" (replayed)" {
		t.Fatalf("rebase labels = (%q, %q)", rebaseState.OursLabel, rebaseState.TheirsLabel)
	}

	// Verify InProgressOperation populates file-based metadata with ZERO subprocesses and omits CurrentSubject.
	origPath := os.Getenv("PATH")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+origPath)
	fastState, err := f.service.InProgressOperation(ctx, repo)
	if err != nil {
		t.Fatalf("zero-subprocess InProgressOperation during rebase: %v", err)
	}
	if !fastState.InProgress || fastState.Kind != model.OpRebase || fastState.CurrentSHA != sideShort || fastState.OntoSHA != mainShort || fastState.HeadName != "side" || fastState.CurrentSubject != "" {
		t.Fatalf("fastState = %+v", fastState)
	}
	// Strict zero-subprocess InProgressOperation must not invoke git even on a subdirectory.
	subDir := filepath.Join(repo, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, subErr := f.service.InProgressOperation(ctx, subDir); subErr == nil || strings.Contains(subErr.Error(), "exit status 99") {
		t.Fatalf("InProgressOperation(subDir) err = %v, want read-only error without invoking git", subErr)
	}
	t.Setenv("PATH", origPath)

	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort rebase: %v", err)
	}

	// 3. Cherry-pick conflict metadata.
	f.git(repo, "switch", "main")
	if _, err := f.service.CherryPick(ctx, repo, sideFull); err == nil {
		t.Fatal("expected cherry-pick conflict")
	}
	cpState, err := f.service.OperationState(ctx, repo)
	if err != nil {
		t.Fatalf("cherry-pick OperationState: %v", err)
	}
	if cpState.Kind != model.OpCherryPick || cpState.CurrentSHA != sideShort || cpState.CurrentSubject != sideSubject || cpState.OursLabel != "HEAD" || cpState.TheirsLabel != sideShort+" (cherry-pick)" {
		t.Fatalf("cpState = %+v", cpState)
	}
	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort cherry-pick: %v", err)
	}

	// 4. Revert conflict metadata (stage 3 is parent of REVERT_HEAD, not REVERT_HEAD itself).
	f.commit(repo, "base.txt", "before revert target")
	f.commit(repo, "base.txt", "revert target change")
	targetFull := strings.TrimSpace(f.git(repo, "rev-parse", "HEAD"))
	targetShort := targetFull[:7]
	targetSubject := strings.TrimSpace(f.git(repo, "log", "-1", "--format=%s", "HEAD"))
	f.commit(repo, "base.txt", "later conflicting change")
	if _, err := f.service.Revert(ctx, repo, targetFull); err == nil {
		t.Fatal("expected revert conflict")
	}
	revState, err := f.service.OperationState(ctx, repo)
	if err != nil {
		t.Fatalf("revert OperationState: %v", err)
	}
	if revState.Kind != model.OpRevert || revState.CurrentSHA != targetShort || revState.CurrentSubject != targetSubject || revState.OursLabel != "HEAD" || revState.TheirsLabel != "Parent of "+targetShort+" (revert)" {
		t.Fatalf("revState = %+v", revState)
	}
	if err := f.service.AbortOperation(ctx, repo); err != nil {
		t.Fatalf("abort revert: %v", err)
	}

	// 5. Unmerged without active operation (stash pop conflict).
	f.write(repo, "base.txt", "stashed edit")
	f.git(repo, "stash", "push")
	f.commit(repo, "base.txt", "committed edit")
	if _, err := f.runner.Run(ctx, repo, "stash", "pop"); err == nil {
		t.Fatal("expected stash pop conflict")
	}
	stashState, err := f.service.OperationState(ctx, repo)
	if err != nil {
		t.Fatalf("stash OperationState: %v", err)
	}
	if stashState.InProgress || !stashState.HasConflicts || stashState.OursLabel != "Current (Stage 2)" || stashState.TheirsLabel != "Incoming (Stage 3)" || stashState.CurrentSHA != "" || stashState.CurrentSubject != "" {
		t.Fatalf("stashState = %+v", stashState)
	}
}

func TestResolveConflictRejectsDirectoryPath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newBranchFixture(t)
	repo := f.repo()

	if err := os.MkdirAll(filepath.Join(repo, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(repo, "dir/f", "base f")
	f.write(repo, "dir/other", "base other")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "-m", "add dir files")

	f.git(repo, "switch", "-c", "side")
	f.write(repo, "dir/f", "side f")
	f.git(repo, "commit", "-am", "side edit")

	f.git(repo, "switch", "main")
	f.write(repo, "dir/f", "main f")
	f.git(repo, "commit", "-am", "main edit")

	if _, err := f.service.Merge(ctx, repo, "side", false); err == nil {
		t.Fatal("expected merge conflict on dir/f")
	}
	// Make an unstaged local edit to sibling dir/other.
	f.write(repo, "dir/other", "unsaved sibling edit")

	if err := f.service.ResolveConflict(ctx, repo, "dir", model.ConflictOurs); err == nil {
		t.Fatal("expected ResolveConflict on directory path to fail")
	}
	// Sibling edit and conflict state must remain untouched.
	gotOther, err := os.ReadFile(filepath.Join(repo, "dir", "other"))
	if err != nil || string(gotOther) != "unsaved sibling edit\n" {
		t.Fatalf("dir/other was clobbered: got=%q err=%v", gotOther, err)
	}
	f.assertState(repo, model.OpMerge, "dir/f")
}

func TestResolveConflictRejectsOnDiskDirectoryAtConflictedPath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newBranchFixture(t)
	repo := f.repo()

	f.git(repo, "switch", "-c", "side")
	f.commit(repo, "base.txt", "side version")
	f.git(repo, "switch", "main")
	f.commit(repo, "base.txt", "main version")

	if _, err := f.service.Merge(ctx, repo, "side", false); err == nil {
		t.Fatal("expected merge conflict on base.txt")
	}

	// Replace conflicted file on disk with a directory containing an untracked file.
	conflictPath := filepath.Join(repo, "base.txt")
	if err := os.Remove(conflictPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(conflictPath, 0o755); err != nil {
		t.Fatal(err)
	}
	privatePath := filepath.Join(conflictPath, "private")
	if err := os.WriteFile(privatePath, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, res := range []model.ConflictResolution{
		model.ConflictOurs,
		model.ConflictTheirs,
		model.ConflictMarkResolved,
	} {
		if err := f.service.ResolveConflict(ctx, repo, "base.txt", res); err == nil {
			t.Fatalf("ResolveConflict(%q) succeeded on working-tree directory, want error", res)
		}
		got, err := os.ReadFile(privatePath)
		if err != nil || string(got) != "keep me\n" {
			t.Fatalf("after %q, base.txt/private = %q, err = %v", res, got, err)
		}
		f.assertState(repo, model.OpMerge, "base.txt")
	}
}
