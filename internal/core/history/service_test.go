package history

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func TestListCommitsPaginationAndFilters(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	items, err := service.ListCommits(t.Context(), repo, CommitQuery{})
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("unborn history = %#v, err = %v", items, err)
	}
	writeFile(t, repo, "data[1].txt", "start")
	git("add", ".")
	git("commit", "--author=Alice Example <alice@example.test>", "-m", "import [alpha]")
	writeFile(t, repo, "data1.txt", "match only the literal path")
	git("add", ".")
	git("commit", "--author=Bob Example <bob@example.test>", "-m", "different file")
	writeFile(t, repo, "data[1].txt", "updated")
	git("add", ".")
	git("commit", "--author=Alice Example <alice@example.test>", "-m", "update [ALPHA]")
	git("tag", "latest,test")
	for _, tc := range []struct {
		query CommitQuery
		want  []string
	}{
		{CommitQuery{}, []string{"update [ALPHA]", "different file", "import [alpha]"}},
		{CommitQuery{Skip: 1, Limit: 1}, []string{"different file"}},
		{CommitQuery{Skip: 5}, nil},
		{CommitQuery{Search: "[alpha]"}, []string{"update [ALPHA]", "import [alpha]"}},
		{CommitQuery{Author: "alice@example.test"}, []string{"update [ALPHA]", "import [alpha]"}},
		{CommitQuery{FilePath: "data[1].txt"}, []string{"update [ALPHA]", "import [alpha]"}},
		{CommitQuery{Search: "[alpha]", Author: "Bob"}, nil},
	} {
		items, err := service.ListCommits(t.Context(), repo, tc.query)
		if err != nil {
			t.Fatal(err)
		}
		var subjects []string
		for _, item := range items {
			if item.Date.IsZero() || item.Author == "" || item.Email == "" || !strings.HasPrefix(item.Hash, item.ShortHash) ||
				item.ShortHash == "" {
				t.Fatalf("invalid commit item: %#v", item)
			}
			subjects = append(subjects, item.Subject)
		}
		if !slices.Equal(subjects, tc.want) {
			t.Fatalf("ListCommits(%#v) = %q, want %q", tc.query, subjects, tc.want)
		}
		if (tc.query.Search != "" || tc.query.Author != "" || tc.query.FilePath != "") && len(items) > 0 {
			assertGraphRails(t, items)
			if !items[0].Graph.Disconnected || len(items[0].Graph.Outgoing) != 0 || len(items[0].Parents) != 1 {
				t.Fatalf("expected a gap for %+v: %+v", tc.query, items[0])
			}
		}
	}
	items, err = service.ListCommits(t.Context(), repo, CommitQuery{Limit: 1})
	if err != nil || len(items) != 1 || !slices.Contains(items[0].Refs, "HEAD -> main") ||
		!slices.Contains(items[0].Refs, "tag: latest,test") {
		t.Fatalf("decorated log = %#v, err = %v", items, err)
	}
	if items[0].Graph == nil || !items[0].Graph.IsHead || len(items[0].Parents) != 1 || len(items[0].Graph.Outgoing) != 1 || items[0].Body != "" {
		t.Fatalf("commit graph and parents = %#v", items[0])
	}
	if _, err := service.ListCommits(t.Context(), t.TempDir(), CommitQuery{}); err == nil {
		t.Fatal("history succeeded outside a repository")
	}
}

func TestListCommitsSortOrderAndAuthorDate(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	const authorDate = "2019-12-01T10:00:00+08:00"
	t.Setenv("GIT_AUTHOR_DATE", authorDate)
	commit := func(day, subject string, args ...string) {
		t.Helper()
		t.Setenv("GIT_COMMITTER_DATE", "2020-01-"+day+"T12:00:00Z")
		git(append([]string{"commit", "--allow-empty", "-m", subject}, args...)...)
	}
	commit("01", "base")
	git("branch", "side")
	commit("02", "main one")
	commit("04", "main two", "--cleanup=verbatim", "-m", " \t")
	git("switch", "side")
	commit("03", "side one")
	commit("05", "side two")
	git("switch", "main")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-06T12:00:00Z")
	git("merge", "--no-ff", "-m", "merge", "-m", "First line.\nSecond line.", "side")

	dateOrder := []string{"merge", "side two", "main two", "side one", "main one", "base"}
	topoOrder := []string{"merge", "side two", "side one", "main two", "main one", "base"}
	for _, query := range []CommitQuery{{}, {AllBranches: true}, {Ref: "refs/heads/main"}} {
		for _, order := range []model.CommitSortOrder{"", model.SortByDate, model.SortByTopo} {
			query.SortOrder = order
			items, err := service.ListCommits(t.Context(), repo, query)
			if err != nil {
				t.Fatalf("ListCommits(%+v): %v", query, err)
			}
			var subjects []string
			for _, item := range items {
				subjects = append(subjects, item.Subject)
				if item.Date.Format(time.RFC3339) != authorDate || item.HasBody != (item.Subject == "merge") || item.Body != "" {
					t.Errorf("unexpected history metadata: %+v", item)
				}
			}
			want := dateOrder
			if order == model.SortByTopo {
				want = topoOrder
			}
			if !slices.Equal(subjects, want) {
				t.Errorf("ListCommits(%+v) = %q, want %q", query, subjects, want)
			}
		}
	}
}

func TestListCommitsSearchBySHA(t *testing.T) {
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T12:00:00Z")
	repo, git, service := testRepo(t, nil)
	const missing = "0000000000000000000000000000000000000000"
	if items, err := service.ListCommits(t.Context(), repo, CommitQuery{Search: missing}); err != nil || len(items) != 0 {
		t.Fatalf("unborn SHA search = %#v, %v", items, err)
	}
	writeFile(t, repo, "data[1].txt", "SHA search path")
	git("add", ".")
	git("commit", "--author=Alice <alice@example.test>", "-m", "Fix old bug", "-m", "Detailed body.")
	hash := strings.TrimSpace(git("rev-parse", "HEAD"))
	if len(hash) != 40 {
		t.Fatalf("test needs SHA-1 commits, got %q", hash)
	}
	blob := strings.TrimSpace(git("rev-parse", "HEAD:data[1].txt"))
	tree := strings.TrimSpace(git("rev-parse", "HEAD^{tree}"))
	git("tag", "-m", "annotated", "annotated")
	tag := strings.TrimSpace(git("rev-parse", "refs/tags/annotated"))
	git("commit", "--allow-empty", "-m", "Mention "+hash)
	mention := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("commit", "--allow-empty", "-m", "Most recent")
	if items, err := service.ListCommits(t.Context(), repo, CommitQuery{Limit: 1}); err != nil || len(items) != 1 || items[0].Hash == hash {
		t.Fatalf("baseline history = %#v, %v", items, err)
	}
	for _, tc := range []struct {
		name string
		q    CommitQuery
		want []string
	}{
		{"full beyond limit", CommitQuery{Search: hash, Limit: 1}, []string{hash}},
		{"short", CommitQuery{Search: hash[:7], Limit: 1}, []string{hash}},
		{"prefix", CommitQuery{Search: hash[:4], Limit: 1}, []string{hash}},
		{"uppercase with whitespace", CommitQuery{Search: " " + strings.ToUpper(hash) + " ", Limit: 1}, []string{hash}},
		{"SHA before message", CommitQuery{Search: hash, Limit: 2}, []string{hash, mention}},
		{"message on next page", CommitQuery{Search: hash, Skip: 1, Limit: 1}, []string{mention}},
		{"past end", CommitQuery{Search: hash, Skip: 2, Limit: 1}, nil},
		{"message with author filter", CommitQuery{Search: hash, Author: "Grove Test"}, []string{mention}},
		{"SHA with author filter", CommitQuery{Search: hash, Author: "alice@example.test"}, []string{hash}},
		{"SHA with literal path filter", CommitQuery{Search: hash, FilePath: "data[1].txt"}, []string{hash}},
		{"SHA for absent path", CommitQuery{Search: hash, FilePath: "data1.txt"}, nil},
		{"missing SHA", CommitQuery{Search: missing}, nil},
		{"blob SHA", CommitQuery{Search: blob}, nil},
		{"tree SHA", CommitQuery{Search: tree}, nil},
		{"annotated tag object SHA", CommitQuery{Search: tag}, nil},
		{"case-insensitive message", CommitQuery{Search: "fix"}, []string{hash}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items, err := service.ListCommits(t.Context(), repo, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, item := range items {
				got = append(got, item.Hash)
				if item.Graph == nil {
					t.Fatalf("missing graph for %s", item.Hash)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("commits = %v, want %v", got, tc.want)
			}
			assertGraphRails(t, items)
			if len(items) > 0 && items[0].Hash == hash && tc.q.Search != "fix" {
				if item := items[0]; item.Subject != "Fix old bug" || item.Author != "Alice" || item.Email != "alice@example.test" ||
					item.Date.IsZero() || !item.HasBody || item.Body != "Detailed body.\n" || !slices.Contains(item.Refs, "tag: annotated") {
					t.Fatalf("incomplete SHA result: %+v", item)
				}
			}
		})
	}
}

func TestListCommitsSHAAndMessageDeduplication(t *testing.T) {
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T12:00:00Z")
	repo, git, service := testRepo(t, nil)
	// The commit's subject mentions its own prefix, also shared by a blob.
	git("commit", "--allow-empty", "-m", "abcd 1856")
	hash := strings.TrimSpace(git("rev-parse", "HEAD"))
	writeFile(t, repo, "blob", "blob collision 125990\n")
	blob := strings.TrimSpace(git("hash-object", "-w", "blob"))
	if !strings.HasPrefix(hash, "abcd") || !strings.HasPrefix(blob, "abcd") {
		t.Fatalf("invalid collision fixture: commit = %s, blob = %s", hash, blob)
	}
	git("commit", "--allow-empty", "-m", "Mention ABCD")
	mention := strings.TrimSpace(git("rev-parse", "HEAD"))
	query := CommitQuery{Search: "ABCD"}
	items, err := service.ListCommits(t.Context(), repo, query)
	if err != nil || len(items) != 2 || items[0].Hash != hash || items[1].Hash != mention {
		t.Fatalf("SHA and message results = %#v, %v", items, err)
	}
	query.Skip, query.Limit = 1, 1
	items, err = service.ListCommits(t.Context(), repo, query)
	if err != nil || len(items) != 1 || items[0].Hash != mention {
		t.Fatalf("deduplicated next page = %#v, %v", items, err)
	}
}

func TestAllBranchesHistoryExcludesHiddenRefs(t *testing.T) {
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
	repo, git, service := testRepo(t, nil)
	git("config", "log.initialDecorationSet", "all")
	git("commit", "--allow-empty", "-m", "visible")
	tree := strings.TrimSpace(git("rev-parse", "HEAD^{tree}"))
	hidden := strings.TrimSpace(git("commit-tree", tree, "-p", "HEAD", "-m", "hidden"))
	for _, ref := range []string{"refs/orca/checkpoints/hidden", "refs/t3/hidden", "refs/stash"} {
		git("update-ref", ref, hidden)
	}
	for _, ref := range []string{"refs/orca/checkpoints/visible", "refs/t3/visible", "refs/codex/visible"} {
		git("update-ref", ref, "HEAD")
	}

	query := CommitQuery{AllBranches: true}
	items, err := service.ListCommits(t.Context(), repo, query)
	if err != nil || len(items) != 1 || items[0].Subject != "visible" || !slices.Equal(items[0].Refs, []string{"HEAD -> main"}) {
		t.Fatalf("all-branch history = %#v, err = %v", items, err)
	}
	detail, err := service.GetCommitDetail(t.Context(), repo, items[0].Hash)
	if err != nil || !slices.Equal(detail.Refs, items[0].Refs) {
		t.Fatalf("commit detail refs = %v, err = %v", detail.Refs, err)
	}
	query.Search = hidden
	items, err = service.ListCommits(t.Context(), repo, query)
	if err != nil || len(items) != 1 || items[0].Hash != hidden || len(items[0].Refs) != 0 {
		t.Fatalf("explicit SHA search = %#v, err = %v", items, err)
	}
}

func TestAllBranchesHistoryIncludesPublicRefsAndDetachedHEAD(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	git("commit", "--allow-empty", "-m", "base")
	tree := strings.TrimSpace(git("rev-parse", "HEAD^{tree}"))
	for _, fixture := range []struct{ ref, subject string }{
		{"refs/heads/topic", "branch tip"},
		{"refs/remotes/origin/topic", "remote tip"},
		{"refs/tags/v1", "tagged tip"},
	} {
		tip := strings.TrimSpace(git("commit-tree", tree, "-p", "HEAD", "-m", fixture.subject))
		git("update-ref", fixture.ref, tip)
	}
	git("switch", "--detach")
	git("commit", "--allow-empty", "-m", "detached tip")

	items, err := service.ListCommits(t.Context(), repo, CommitQuery{AllBranches: true})
	want := map[string][]string{
		"base": {"main"}, "branch tip": {"topic"}, "remote tip": {"origin/topic"},
		"tagged tip": {"tag: v1"}, "detached tip": {"HEAD"},
	}
	got := make(map[string][]string)
	for _, item := range items {
		got[item.Subject] = item.Refs
	}
	if err != nil || len(items) != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("all-branch history = %v, err = %v, want %v", got, err, want)
	}
}

func TestAllBranchesHistoryWithUnbornHEAD(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	query := CommitQuery{AllBranches: true}
	items, err := service.ListCommits(t.Context(), repo, query)
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("unborn all-branch history = %#v, err = %v", items, err)
	}
	git("commit", "--allow-empty", "-m", "other branch")
	git("symbolic-ref", "HEAD", "refs/heads/unborn")
	items, err = service.ListCommits(t.Context(), repo, query)
	if err != nil || len(items) != 1 || items[0].Subject != "other branch" || !slices.Equal(items[0].Refs, []string{"main"}) {
		t.Fatalf("unborn all-branch history with another branch = %#v, err = %v", items, err)
	}
}

func TestAllBranchesHistoryAndCommitDetail(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-04T12:00:00Z")
	git("commit", "--allow-empty", "-m", "base")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("switch", "-c", "side")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-02T12:00:00Z")
	git("commit", "--allow-empty", "-m", "side")
	side := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("switch", "main")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-03T12:00:00Z")
	git("commit", "--allow-empty", "-m", "main")
	main := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("merge", "--no-ff", "-m", "merge", "-m", "Body one.\n\nBody two.", "side")
	merge := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("switch", "-c", "unmerged", base)
	git("commit", "--allow-empty", "-m", "unmerged")
	unmerged := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("switch", "--detach", merge)

	items, err := service.ListCommits(t.Context(), repo, CommitQuery{AllBranches: true})
	if err != nil || len(items) != 5 {
		t.Fatalf("all-branch history = %#v, err = %v", items, err)
	}
	wantParents := map[string][]string{
		merge: {main, side}, main: {base}, side: {base}, unmerged: {base}, base: nil,
	}
	positions := make(map[string]int)
	for i, item := range items {
		positions[item.Hash] = i
		if item.Graph == nil || item.Graph.IsHead != (item.Hash == merge) ||
			item.Graph.IsMerge != (item.Hash == merge) || item.HasBody != (item.Hash == merge) ||
			!slices.Equal(item.Parents, wantParents[item.Hash]) {
			t.Fatalf("unexpected topology for %+v: %+v", item, item.Graph)
		}
	}
	for _, item := range items {
		for _, parent := range item.Parents {
			if positions[parent] <= positions[item.Hash] {
				t.Fatalf("parent %s appeared before %s", parent, item.Hash)
			}
		}
	}
	page, err := service.ListCommits(t.Context(), repo, CommitQuery{AllBranches: true, Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("first page = %#v, err = %v", page, err)
	}
	rest, err := service.ListCommits(t.Context(), repo, CommitQuery{AllBranches: true, Skip: 2})
	if err != nil || len(rest) != 3 {
		t.Fatalf("second page = %#v, err = %v", rest, err)
	}
	combined := append(page, rest...)
	BuildGraph(combined, merge)
	if !reflect.DeepEqual(combined, items) {
		t.Fatal("paginated graph does not match a single query")
	}
	head, err := service.ListCommits(t.Context(), repo, CommitQuery{})
	if err != nil || len(head) != 4 || head[len(head)-1].Hash != base {
		t.Fatalf("HEAD-only history = %#v, err = %v", head, err)
	}
	detail, err := service.GetCommitDetail(t.Context(), repo, merge)
	if err != nil || detail.Hash != merge || detail.Subject != "merge" || !detail.HasBody || detail.Body != "Body one.\n\nBody two.\n" ||
		detail.Author != "Grove Test" || detail.Email != "grove@example.test" || detail.Date.IsZero() ||
		!slices.Equal(detail.Parents, []string{main, side}) || !slices.Contains(detail.Refs, "HEAD") {
		t.Fatalf("commit detail = %#v, err = %v", detail, err)
	}
	for _, invalid := range []string{"", "--all", "missing", base + ".." + merge} {
		if _, err := service.GetCommitDetail(t.Context(), repo, invalid); err == nil {
			t.Errorf("GetCommitDetail accepted %q", invalid)
		}
	}
}

func TestGetCommitFilesAndDiffOnRoot(t *testing.T) {
	cfg := config.Default()
	cfg.Diff.MaxFileLines = 12
	repo, git, service := testRepo(t, cfg)
	name := "root\tfile.go"
	if runtime.GOOS == "windows" {
		name = "root file.go"
	}
	writeFile(t, repo, name, "package p\nvar Root = 1")
	writeFile(t, repo, "asset", "binary\x00bytes")
	writeFile(t, repo, "large", strings.Repeat("line\n", 20))
	git("add", ".")
	git("commit", "-m", "root")
	hash := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("commit", "--allow-empty", "-m", "later")
	changes, err := service.GetCommitFiles(t.Context(), repo, hash)
	if err != nil || len(changes) != 3 ||
		!slices.Contains(changes, model.FileChange{Path: name, Status: "A", Additions: 2}) ||
		!slices.Contains(changes, model.FileChange{Path: "asset", Status: "A", IsBinary: true}) ||
		!slices.Contains(changes, model.FileChange{Path: "large", Status: "A", Additions: 20}) {
		t.Fatalf("root commit files = %#v, err = %v", changes, err)
	}
	file, err := service.GetCommitFileDiff(t.Context(), repo, hash, name, diff.DiffOptions{Highlight: true})
	if err != nil || file.Status != "A" || len(file.Hunks) != 1 || file.Hunks[0].OldCount != 0 ||
		file.Hunks[0].NewCount != 2 || len(file.Hunks[0].Lines[0].Tokens) == 0 {
		t.Fatalf("root commit diff = %#v, err = %v", file, err)
	}
	file, err = service.GetCommitFileDiff(t.Context(), repo, hash, "large", diff.DiffOptions{Highlight: true})
	if err != nil || !file.TooLarge || !file.Truncated || len(file.Hunks) != 0 {
		t.Fatalf("large root commit diff = %#v, err = %v", file, err)
	}
	file, err = service.GetCommitFileDiff(t.Context(), repo, hash, "large", diff.DiffOptions{Force: true})
	if err != nil || file.TooLarge || len(file.Hunks) != 1 || file.Hunks[0].NewCount != 20 {
		t.Fatalf("forced root commit diff = %#v, err = %v", file, err)
	}
	file, err = service.GetCommitFileDiff(t.Context(), repo, hash, "asset", diff.DiffOptions{})
	if err != nil || !file.IsBinary || len(file.Hunks) != 0 {
		t.Fatalf("binary root commit diff = %#v, err = %v", file, err)
	}
	if _, err := service.GetCommitFiles(t.Context(), repo, "--all"); err == nil {
		t.Fatal("commit selector accepted a Git option")
	}
}

func TestMergeCommitUsesFirstParent(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	git("commit", "--allow-empty", "-m", "root")
	git("switch", "-c", "feature")
	writeFile(t, repo, "feature.txt", "feature")
	git("add", ".")
	git("commit", "-m", "feature")
	git("switch", "main")
	writeFile(t, repo, "main.txt", "main")
	git("add", ".")
	git("commit", "-m", "main")
	git("merge", "--no-ff", "-m", "merge feature", "feature")
	changes, err := service.GetCommitFiles(t.Context(), repo, "HEAD")
	want := model.FileChange{Path: "feature.txt", Status: "A", Additions: 1}
	if err != nil || !slices.Equal(changes, []model.FileChange{want}) {
		t.Fatalf("merge commit changes = %#v, err = %v", changes, err)
	}
	result, err := service.GetCommitFileDiff(t.Context(), repo, "HEAD", "feature.txt", diff.DiffOptions{})
	if err != nil || len(result.Hunks) != 1 || result.Hunks[0].Lines[0].Text != "feature" {
		t.Fatalf("merge commit diff = %#v, err = %v", result, err)
	}
}

func testRepo(t *testing.T, cfg *config.Config) (string, func(...string) string, *Service) {
	t.Helper()
	repo := t.TempDir()
	runner := gitexec.NewRunner(2)
	t.Cleanup(runner.Close)
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return out
	}
	git("init", "--initial-branch=main", "--template=")
	git("config", "user.name", "Grove Test")
	git("config", "user.email", "grove@example.test")
	git("config", "commit.gpgSign", "false")
	return repo, git, NewService(runner, cfg, highlight.NewDefault())
}

func writeFile(t *testing.T, repo, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseCommitsCompactSlabNoBodyRetention(t *testing.T) {
	t.Parallel()
	largeBody := strings.Repeat("body-payload-", 64<<10)
	raw := []byte(
		"1111111111111111111111111111111111111111\x001111111\x00Alice\x00alice@example.test\x002024-01-02T03:04:05Z\x00subject one\x00HEAD -> main, tag: v1\x002222222222222222222222222222222222222222\x00" + largeBody + "\x00" +
			"2222222222222222222222222222222222222222\x002222222\x00Bob\x00bob@example.test\x002024-01-01T03:04:05Z\x00subject two\x00\x00\x00 \t\r\n \x00",
	)
	rawStart := uintptr(unsafe.Pointer(unsafe.SliceData(raw)))
	rawEnd := rawStart + uintptr(len(raw))
	assertDetached := func(label, s string) {
		t.Helper()
		if s == "" {
			return
		}
		ptr := uintptr(unsafe.Pointer(unsafe.StringData(s)))
		if ptr >= rawStart && ptr < rawEnd {
			t.Fatalf("%s retains backing array of raw input buffer", label)
		}
	}

	items, err := parseCommits(raw, false)
	if err != nil || len(items) != 2 {
		t.Fatalf("parseCommits(includeBody=false) = %+v, err = %v", items, err)
	}
	if !items[0].HasBody || items[0].Body != "" || items[1].HasBody || items[1].Body != "" {
		t.Fatalf("unexpected body metadata: %+v", items)
	}
	if !slices.Equal(items[0].Refs, []string{"HEAD -> main", "tag: v1"}) || !slices.Equal(items[0].Parents, []string{"2222222222222222222222222222222222222222"}) || items[1].Refs != nil || len(items[1].Parents) != 0 {
		t.Fatalf("unexpected refs/parents: %+v", items)
	}
	for _, item := range items {
		assertDetached("Hash", item.Hash)
		assertDetached("ShortHash", item.ShortHash)
		assertDetached("Author", item.Author)
		assertDetached("Email", item.Email)
		assertDetached("Subject", item.Subject)
		for _, ref := range item.Refs {
			assertDetached("Ref", ref)
		}
		for _, parent := range item.Parents {
			assertDetached("Parent", parent)
		}
	}

	withBody, err := parseCommits(raw, true)
	if err != nil || len(withBody) != 2 || withBody[0].Body != largeBody || !withBody[0].HasBody || withBody[1].HasBody {
		t.Fatalf("parseCommits(includeBody=true) = len %d, err = %v", len(withBody), err)
	}
	assertDetached("Body", withBody[0].Body)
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
