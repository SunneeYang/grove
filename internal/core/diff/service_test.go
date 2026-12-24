package diff

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func TestWorktreeDiffAndCounts(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	name := "hello world.go"
	writeFile(t, repo, name, "package p\n\nvar Original = 1\nvar Unchanged = 2\n")
	git("add", "--", name)
	git("commit", "-m", "initial")
	writeFile(t, repo, name, "package p\n\nvar Staged = 1\nvar Unchanged = 2\n")
	git("add", "--", name)
	writeFile(t, repo, name, "package p\n\nvar Staged = 1\nvar Working = 2")
	writeFile(t, repo, "new.txt", "newline\n+literal")
	writeFile(t, repo, "new.bin", "\x00one")
	changes, err := service.ListChanges(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	assertChange(t, changes, model.FileChange{Path: name, Status: "M", Staged: true, Additions: 1, Deletions: 1})
	assertChange(t, changes, model.FileChange{Path: name, Status: "M", Additions: 1, Deletions: 1})
	assertChange(t, changes, model.FileChange{Path: "new.txt", Status: "?", Additions: 2})
	assertChange(t, changes, model.FileChange{Path: "new.bin", Status: "?", IsBinary: true})

	file, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{ContextLines: 1, Highlight: true})
	if err != nil || file.Status != "M" || len(file.Hunks) != 1 || file.FileBytes != int64(len(file.Raw)) {
		t.Fatalf("working diff = %#v, err = %v", file, err)
	}
	hunk := file.Hunks[0]
	if hunk.Header != "@@ -3,2 +3,2 @@ package p" || hunk.OldStart != 3 || hunk.NewStart != 3 ||
		hunk.OldCount != 2 || hunk.NewCount != 2 || len(hunk.Lines) != 4 {
		t.Fatalf("hunk = %#v", hunk)
	}
	for i, want := range []model.DiffLine{
		{Kind: model.DiffContext, OldLine: 3, NewLine: 3, Text: "var Staged = 1"},
		{Kind: model.DiffDeletion, OldLine: 4, Text: "var Unchanged = 2"},
		{Kind: model.DiffAddition, NewLine: 4, Text: "var Working = 2"},
		{Kind: model.DiffMeta, Text: noNewline},
	} {
		line := hunk.Lines[i]
		if line.Kind != want.Kind || line.OldLine != want.OldLine || line.NewLine != want.NewLine || line.Text != want.Text ||
			(len(line.Tokens) > 0) != (want.Kind != model.DiffMeta) {
			t.Fatalf("line %d = %#v, want %#v", i, line, want)
		}
	}
	staged, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{Staged: true})
	if err != nil || !strings.Contains(staged.Raw, "-var Original") || strings.Contains(staged.Raw, "var Working") {
		t.Fatalf("staged diff = %#v, err = %v", staged, err)
	}
	git("config", "diff.suppressBlankEmpty", "true")
	if file, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{}); err != nil ||
		len(file.Hunks) != 1 || file.Hunks[0].Lines[1].Kind != model.DiffContext || file.Hunks[0].Lines[1].Text != "" {
		t.Fatalf("blank context with diff.suppressBlankEmpty = %#v, err = %v", file, err)
	}
	newFile, err := service.GetFileDiff(t.Context(), repo, "new.txt", DiffOptions{})
	if err != nil || newFile.Status != "?" || len(newFile.Hunks) != 1 || newFile.TotalLines != 2 ||
		newFile.Hunks[0].Lines[1].Text != "+literal" || newFile.Hunks[0].Lines[2].Text != noNewline {
		t.Fatalf("untracked diff = %#v, err = %v", newFile, err)
	}
	binary, err := service.GetFileDiff(t.Context(), repo, "new.bin", DiffOptions{Force: true, Highlight: true})
	if err != nil || !binary.IsBinary || len(binary.Hunks) != 0 {
		t.Fatalf("binary diff = %#v, err = %v", binary, err)
	}
}

func TestBinaryPatchMarker(t *testing.T) {
	service := NewService(nil, nil, nil)
	file := model.FileDiff{}
	const header = "diff --git a/image b/image\n"
	const payload = header + "GIT binary patch\nliteral 4\n12345\n"
	raw, err := service.measure(t.Context(), strings.NewReader(payload), &file, true, header)
	if err != nil || raw != "" || !file.IsBinary || file.FileBytes != int64(len(payload)) || file.TotalLines != 4 {
		t.Fatalf("binary marker = %#v, raw = %q, err = %v", file, raw, err)
	}
}

func TestDiffLimitsAndBinary(t *testing.T) {
	cfg := config.Default()
	cfg.Diff.MaxFileBytes = 512
	cfg.Diff.MaxFileLines = 20
	repo, git, service := testRepo(t, cfg)
	for _, name := range []string{"many-lines.txt", "long-line.txt", "binary.bin", "nulbyte.txt"} {
		writeFile(t, repo, name, "old\n")
	}
	writeFile(t, repo, ".gitattributes", "nulbyte.txt diff\n")
	git("add", ".")
	git("commit", "-m", "initial")
	writeFile(t, repo, "many-lines.txt", strings.Repeat("x\n", 40))
	long := strings.Repeat("x", 64*1024)
	writeFile(t, repo, "long-line.txt", long)
	writeFile(t, repo, "new-long.txt", long)
	writeFile(t, repo, "binary.bin", "\x00tracked binary")
	writeFile(t, repo, "nulbyte.txt", "\x00explicit text attribute")
	for _, name := range []string{"many-lines.txt", "long-line.txt", "new-long.txt"} {
		collapsed, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{Highlight: true})
		if err != nil || !collapsed.TooLarge || !collapsed.Truncated || len(collapsed.Hunks) != 0 || collapsed.Raw != "" {
			t.Fatalf("collapsed %s = %#v, err = %v", name, collapsed, err)
		}
		forced, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{Force: true})
		if err != nil || forced.TooLarge || forced.Truncated || len(forced.Hunks) != 1 ||
			collapsed.FileBytes != forced.FileBytes || collapsed.TotalLines != forced.TotalLines {
			t.Fatalf("forced %s has %d hunks (%v), size %d/%d vs %d/%d",
				name, len(forced.Hunks), err, collapsed.FileBytes, collapsed.TotalLines, forced.FileBytes, forced.TotalLines)
		}
		if name == "new-long.txt" && (forced.TotalLines != 1 || forced.FileBytes != int64(len(long))) {
			t.Fatalf("untracked long line size = %d/%d", forced.FileBytes, forced.TotalLines)
		}
	}
	for _, name := range []string{"binary.bin", "nulbyte.txt"} {
		got, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{Force: true, Highlight: true})
		if err != nil || !got.IsBinary || len(got.Hunks) != 0 {
			t.Fatalf("binary %s = %#v, err = %v", name, got, err)
		}
	}
}

func TestStageUnstageAndDiscardFiles(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	path := "literal[xy].txt"
	writeFile(t, repo, "literalx.txt", "do not touch")
	writeFile(t, repo, path, "base\n")
	if err := service.StageFiles(ctx, repo, []string{path}); err != nil {
		t.Fatal(err)
	}
	if got := git("ls-files", "-z"); got != path+"\x00" {
		t.Fatalf("staged paths = %q", got)
	}
	if err := service.UnstageFiles(ctx, repo, []string{path}); err != nil || git("ls-files") != "" {
		t.Fatalf("unborn unstage: %v", err)
	}
	git("--literal-pathspecs", "add", "--", path)
	git("commit", "-m", "base")
	writeFile(t, repo, path, "index\n")
	if err := service.StageFiles(ctx, repo, []string{path}); err != nil {
		t.Fatal(err)
	}
	if err := service.UnstageFiles(ctx, repo, []string{path}); err != nil || git("show", ":"+path) != "base\n" {
		t.Fatalf("unstage: %v", err)
	}
	if err := service.StageFiles(ctx, repo, []string{path}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, path, "worktree\n")
	newFile := "untracked[abc].txt"
	writeFile(t, repo, newFile, "discard this file")
	writeFile(t, repo, "untrackeda.txt", "keep this file")
	for _, invalid := range []string{"../escape", "a/../../escape", ".", ".git/config", filepath.Join(repo, path)} {
		if err := service.DiscardFiles(ctx, repo, []string{path, invalid}); err == nil {
			t.Fatalf("discard accepted %q", invalid)
		}
	}
	if got := readFile(t, repo, path); got != "worktree\n" {
		t.Fatalf("validation discarded worktree data: %q", got)
	}
	external := t.TempDir()
	writeFile(t, external, "keep", "outside")
	if err := os.Symlink(external, filepath.Join(repo, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := service.DiscardFiles(ctx, repo, []string{"outside/keep"}); err == nil {
		t.Fatal("discard accepted a path through a symlink outside the repo")
	}
	if err := service.DiscardFiles(ctx, repo, []string{path, newFile}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, repo, path); got != "index\n" {
		t.Fatalf("discard restored %q, want index contents", got)
	}
	if _, err := os.Stat(filepath.Join(repo, newFile)); !os.IsNotExist(err) {
		t.Fatalf("discard left untracked file: %v", err)
	}
	readFile(t, repo, "untrackeda.txt")
	readFile(t, external, "keep")
}

func TestStageAndUnstageHunks(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	name := "quoted café\tline\nname.txt"
	if runtime.GOOS == "windows" {
		name = "quoted café line name.txt"
	}
	middle := strings.Repeat("unchanged\n", 12)
	base := "old first\n" + middle + "old last"
	changed := "new first\n" + middle + "new last"
	writeFile(t, repo, name, base)
	git("add", "--", name)
	git("commit", "-m", "base")
	writeFile(t, repo, name, changed)
	file, err := service.GetFileDiff(ctx, repo, name, DiffOptions{})
	if err != nil || len(file.Hunks) != 2 {
		t.Fatalf("hunks = %#v, err = %v", file.Hunks, err)
	}
	if err := service.StageHunk(ctx, repo, name, file.Hunks[1], false); err != nil {
		t.Fatal(err)
	}
	if got := git("show", ":"+name); got != "old first\n"+middle+"new last" {
		t.Fatalf("partial stage = %q", got)
	}
	staged, err := service.GetFileDiff(ctx, repo, name, DiffOptions{Staged: true})
	if err != nil || len(staged.Hunks) != 1 {
		t.Fatalf("staged hunks = %#v, err = %v", staged.Hunks, err)
	}
	if err := service.StageHunk(ctx, repo, name, staged.Hunks[0], true); err != nil {
		t.Fatal(err)
	}
	if got := git("show", ":"+name); got != base || readFile(t, repo, name) != changed {
		t.Fatalf("unstage changed index or worktree incorrectly: %q", got)
	}
	invalid := file.Hunks[0]
	invalid.Lines[0].Text += "\n+injected"
	if err := service.StageHunk(ctx, repo, name, invalid, false); err == nil {
		t.Fatal("accepted an embedded patch line")
	}
}

func TestDiscardHunk(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	name := "multi.txt"
	middle := strings.Repeat("unchanged\n", 12)
	base := "old first\n" + middle + "old last\n"
	changed := "new first\n" + middle + "new last\n"
	writeFile(t, repo, name, base)
	git("add", "--", name)
	git("commit", "-m", "base")
	writeFile(t, repo, name, changed)

	file, err := service.GetFileDiff(ctx, repo, name, DiffOptions{})
	if err != nil || len(file.Hunks) != 2 {
		t.Fatalf("hunks = %#v, err = %v", file.Hunks, err)
	}
	if err := service.DiscardHunk(ctx, repo, name, file.Hunks[0]); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, repo, name), "old first\n"+middle+"new last\n"; got != want {
		t.Fatalf("after discarding hunk 0 = %q, want %q", got, want)
	}
	if got := git("show", ":"+name); got != base {
		t.Fatalf("discard hunk modified index: %q", got)
	}
	if err := service.DiscardHunk(ctx, repo, "../escape", file.Hunks[1]); err == nil {
		t.Fatal("discard hunk accepted escaping path")
	}
	invalid := file.Hunks[1]
	invalid.Lines[0].Text += "\x00bad"
	if err := service.DiscardHunk(ctx, repo, name, invalid); err == nil {
		t.Fatal("discard hunk accepted NUL in line")
	}
}

func TestStageHunkWholeFiles(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	name := "file with spaces"
	writeFile(t, repo, name, "new\n")
	apply := func(staged bool) {
		t.Helper()
		file, err := service.GetFileDiff(ctx, repo, name, DiffOptions{Staged: staged})
		if err != nil || len(file.Hunks) != 1 {
			t.Fatalf("got %#v, %v", file, err)
		}
		if err := service.StageHunk(ctx, repo, name, file.Hunks[0], staged); err != nil {
			t.Fatal(err)
		}
	}
	apply(false)
	if got := git("show", ":"+name); got != "new\n" {
		t.Fatalf("staged new file = %q", got)
	}
	apply(true)
	if got := git("ls-files"); got != "" {
		t.Fatalf("unborn hunk unstage left %q", got)
	}
	apply(false)
	git("commit", "-m", "add")
	if err := os.Remove(filepath.Join(repo, name)); err != nil {
		t.Fatal(err)
	}
	apply(false)
	if got := git("ls-files"); got != "" {
		t.Fatalf("staged deletion retained %q", got)
	}
	apply(true)
	if got := git("show", ":"+name); got != "new\n" {
		t.Fatalf("unstaged deletion index = %q", got)
	}
}

func TestUntrackedSymlinkDiff(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	external := t.TempDir()
	writeFile(t, external, "private", "target content")
	name, target := "link.txt", filepath.Join(external, "private")
	if err := os.Symlink(target, filepath.Join(repo, name)); err != nil {
		t.Fatal(err)
	}
	result, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{})
	if err != nil || len(result.Hunks) != 1 || !strings.Contains(result.Raw, "new file mode 120000") ||
		result.Hunks[0].Lines[0].Text != target || strings.Contains(result.Raw, "target content") {
		t.Fatalf("symlink diff = %#v, err = %v", result, err)
	}
	if err := service.StageHunk(t.Context(), repo, name, result.Hunks[0], false); err != nil {
		t.Fatal(err)
	}
	if git("show", ":"+name) != target || !strings.HasPrefix(git("ls-files", "--stage"), "120000 ") {
		t.Fatal("stage hunk did not preserve the symlink")
	}
}

func TestCommitAmendAndPush(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	writeFile(t, repo, "file", "first\n")
	git("add", "file")
	if _, err := service.Commit(ctx, repo, CommitOptions{Message: " \t "}); err == nil {
		t.Fatal("accepted empty commit message")
	}
	first, err := service.Commit(ctx, repo, CommitOptions{Message: "first version"})
	if err != nil || first+"\n" != git("rev-parse", "HEAD") {
		t.Fatalf("commit hash = %q, err = %v", first, err)
	}
	writeFile(t, repo, "file", "amended\n")
	git("add", "file")
	second, err := service.Commit(ctx, repo, CommitOptions{Amend: true})
	if err != nil || first == second || git("log", "-1", "--format=%s") != "first version\n" ||
		git("rev-list", "--count", "HEAD") != "1\n" {
		t.Fatalf("amend hash = %q, err = %v", second, err)
	}
	remote := t.TempDir()
	if _, err := service.runner.Run(ctx, remote, "init", "--bare"); err != nil {
		t.Fatal(err)
	}
	git("remote", "add", "origin", remote)
	out, err := service.Push(ctx, repo, PushOptions{})
	if err != nil || !strings.Contains(out, "[new branch]") {
		t.Fatalf("push = %q, err = %v", out, err)
	}
	if git("rev-parse", "--abbrev-ref", "@{upstream}") != "origin/main\n" {
		t.Fatal("missing automatic upstream")
	}
	hash, err := service.runner.Run(ctx, remote, "rev-parse", "refs/heads/main")
	if err != nil || strings.TrimSpace(hash) != second {
		t.Fatalf("bare remote hash = %q, err = %v", hash, err)
	}
}

func TestPushOptionsRemoteBranchTagsAndForceWithLease(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()

	writeFile(t, repo, "file", "v1\n")
	git("add", "file")
	first, err := service.Commit(ctx, repo, CommitOptions{Message: "initial"})
	if err != nil {
		t.Fatal(err)
	}

	origin := t.TempDir()
	if _, err := service.runner.Run(ctx, origin, "init", "--bare"); err != nil {
		t.Fatal(err)
	}
	upstream := t.TempDir()
	if _, err := service.runner.Run(ctx, upstream, "init", "--bare"); err != nil {
		t.Fatal(err)
	}
	git("remote", "add", "origin", origin)
	git("remote", "add", "upstream", upstream)

	// Push initial main + tag via PushAllTags.
	git("tag", "v0.1.0")
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "origin", Branch: "main", PushAllTags: true}); err != nil {
		t.Fatalf("push with tags: %v", err)
	}
	if got, err := service.runner.Run(ctx, origin, "rev-parse", "refs/tags/v0.1.0"); err != nil || strings.TrimSpace(got) != first {
		t.Fatalf("remote tag v0.1.0 = %q, err = %v", got, err)
	}

	// Create another branch (not checked out) and push it to a different remote branch without setting upstream.
	git("branch", "topic")
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "upstream", Branch: "topic", RemoteBranch: "release"}); err != nil {
		t.Fatalf("push non-HEAD branch to custom remote branch: %v", err)
	}
	if got, err := service.runner.Run(ctx, upstream, "rev-parse", "refs/heads/release"); err != nil || strings.TrimSpace(got) != first {
		t.Fatalf("upstream release hash = %q, err = %v", got, err)
	}
	if up := strings.TrimSpace(git("for-each-ref", "--format=%(upstream)", "refs/heads/topic")); up != "" {
		t.Fatalf("pushing to different remote branch unexpectedly set upstream to %q", up)
	}

	// Amend main: regular push fails, ForceWithLease succeeds.
	writeFile(t, repo, "file", "v2\n")
	git("add", "file")
	amended, err := service.Commit(ctx, repo, CommitOptions{Amend: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "origin", Branch: "main"}); err == nil {
		t.Fatal("non-force push of amended commit unexpectedly succeeded")
	}
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "origin", Branch: "main", ForceWithLease: true}); err != nil {
		t.Fatalf("force-with-lease push failed: %v", err)
	}
	if got, err := service.runner.Run(ctx, origin, "rev-parse", "refs/heads/main"); err != nil || strings.TrimSpace(got) != amended {
		t.Fatalf("origin main after force-with-lease = %q, want %q, err = %v", got, amended, err)
	}

	// Reject invalid remote and remote branch.
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "--evil", Branch: "main"}); err == nil {
		t.Fatal("accepted flag-like remote name")
	}
	if _, err := service.Push(ctx, repo, PushOptions{Remote: "origin", Branch: "main", RemoteBranch: "bad..ref"}); err == nil {
		t.Fatal("accepted invalid remote branch")
	}
}

func TestBuildMRURL(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	const github = "https://github.com/team/project/compare/release%2Fmain...feature%2Fone?expand=1"
	const gitlab = "https://git.hortorgames.com/org/group/project/-/merge_requests/new?merge_request%5Bsource_branch%5D=feature%2Fone&merge_request%5Btarget_branch%5D=release%2Fmain"
	for _, tc := range []struct{ remote, want string }{
		{"git@github.com:team/project.git", github},
		{"https://github.com/team/project.git/", github},
		{"ssh://git@github.com:2222/team/project.git", github},
		{"git@git.hortorgames.com:org/group/project.git", gitlab},
		{"ssh://git@git.hortorgames.com:2222/org/group/project.git", gitlab},
		{"https://git.hortorgames.com/org/group/project.git", gitlab},
	} {
		got, err := BuildMRURLFromRemote(tc.remote, "feature/one", "release/main")
		if err != nil || got != tc.want {
			t.Fatalf("BuildMRURLFromRemote(%q) = %q, %v, want %q", tc.remote, got, err, tc.want)
		}
	}
	for _, invalid := range []string{"./local", "https://github.com/project.git", "ssh://host/org/../repo"} {
		if _, err := BuildMRURLFromRemote(invalid, "feature", "main"); err == nil {
			t.Fatalf("accepted unsupported remote %q", invalid)
		}
	}
	git("commit", "--allow-empty", "-m", "base")
	git("branch", "develop")
	git("switch", "-c", "feature/one")
	git("remote", "add", "origin", "git@github.com:team/project.git")
	got, err := service.BuildMRURL(t.Context(), repo, "")
	if err != nil || got != "https://github.com/team/project/compare/develop...feature%2Fone?expand=1" {
		t.Fatalf("auto target URL = %q, err = %v", got, err)
	}
}

func TestBranchDiffMergeBaseAndRename(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	ctx := t.Context()
	oldPath, newPath := "old name.go", "new name.go"
	writeFile(t, repo, oldPath, "package p\n"+strings.Repeat("// context\n", 20)+"var Old = 1\n")
	git("add", ".")
	git("commit", "-m", "base")
	git("branch", "develop")
	git("switch", "-c", "feature")
	git("mv", oldPath, newPath)
	writeFile(t, repo, newPath, "package p\n"+strings.Repeat("// context\n", 20)+"var New = 1\n")
	git("add", ".")
	want := model.FileChange{Path: newPath, OldPath: oldPath, Status: "R", Additions: 1, Deletions: 1}
	staged, err := service.ListChanges(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	stagedWant := want
	stagedWant.Staged = true
	assertChange(t, staged, stagedWant)
	stagedDiff, err := service.GetFileDiff(ctx, repo, newPath, DiffOptions{Staged: true})
	if err != nil || stagedDiff.OldPath != oldPath || len(stagedDiff.Hunks) != 1 {
		t.Fatalf("staged rename = %#v, err = %v", stagedDiff, err)
	}
	git("commit", "-m", "feature")
	git("switch", "develop")
	writeFile(t, repo, "base-only", "should be outside the review")
	git("add", ".")
	git("commit", "-m", "advance base")
	git("switch", "feature")
	changes, err := service.GetBranchDiff(ctx, repo, "")
	if err != nil || !slices.Equal(changes, []model.FileChange{want}) {
		t.Fatalf("branch diff = %#v, err = %v", changes, err)
	}
	file, err := service.GetBranchFileDiff(ctx, repo, "develop", newPath, DiffOptions{Highlight: true})
	if err != nil || file.OldPath != oldPath || file.Status != "R" || len(file.Hunks) != 1 ||
		!strings.Contains(file.Raw, "+var New") || len(file.Hunks[0].Lines[0].Tokens) == 0 {
		t.Fatalf("branch file diff = %#v, err = %v", file, err)
	}
}

func TestRangeDiff(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)
	const oldPath = "old name.go"
	newPath := "new\t[name].go"
	if runtime.GOOS == "windows" {
		newPath = "new [name].go"
	}
	const added, deleted = "--added.txt", "deleted.txt"
	writeFile(t, repo, oldPath, "package p\n"+strings.Repeat("// context\n", 20)+"var Before = 1\n")
	writeFile(t, repo, "modified.go", "package p\nvar Original = 1\n")
	writeFile(t, repo, "binary.bin", "\x00before")
	git("add", ".")
	git("commit", "-m", "common base")
	git("switch", "-c", "right")
	git("mv", oldPath, newPath)
	writeFile(t, repo, newPath, "package p\n"+strings.Repeat("// context\n", 20)+"var After = 2\n")
	writeFile(t, repo, "modified.go", "package p\nvar Updated = 2\nvar Extra = 3\n")
	writeFile(t, repo, added, "added\n")
	writeFile(t, repo, "binary.bin", "\x00after")
	git("add", ".")
	git("commit", "-m", "right tree")
	git("tag", "-a", "--no-sign", "right-tag", "-m", "right snapshot")
	right := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("switch", "main")
	writeFile(t, repo, deleted, "left only\nsecond line\n")
	git("add", ".")
	git("commit", "-m", "left tree")
	left := strings.TrimSpace(git("rev-parse", "HEAD"))
	writeFile(t, repo, "modified.go", "worktree only\n")

	for _, tc := range []struct {
		name, from, to string
		reverse        bool
	}{
		{name: "diverged branches", from: "refs/heads/main", to: "refs/heads/right"},
		{name: "reversed branches", from: "right", to: "main", reverse: true},
		{name: "abbreviated commits", from: left[:12], to: right},
		{name: "annotated tag to commit", from: "refs/tags/right-tag", to: left, reverse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []model.FileChange{
				{Path: added, Status: "A", Additions: 1},
				{Path: deleted, Status: "D", Deletions: 2},
				{Path: "modified.go", Status: "M", Additions: 2, Deletions: 1},
				{Path: newPath, OldPath: oldPath, Status: "R", Additions: 1, Deletions: 1},
				{Path: "binary.bin", Status: "M", IsBinary: true},
			}
			removedLine, addedLine := "-var Before = 1", "+var After = 2"
			if tc.reverse {
				want[0] = model.FileChange{Path: added, Status: "D", Deletions: 1}
				want[1] = model.FileChange{Path: deleted, Status: "A", Additions: 2}
				want[2].Additions, want[2].Deletions = 1, 2
				want[3].Path, want[3].OldPath = oldPath, newPath
				removedLine, addedLine = "-var After = 2", "+var Before = 1"
			}
			changes, err := service.GetRangeDiff(t.Context(), repo, tc.from, tc.to)
			if err != nil || len(changes) != len(want) {
				t.Fatalf("range changes = %#v, err = %v", changes, err)
			}
			for _, change := range want {
				assertChange(t, changes, change)
				file, err := service.GetRangeFileDiff(t.Context(), repo, tc.from, tc.to, change.Path, DiffOptions{Highlight: true})
				if err != nil || file.Path != change.Path || file.OldPath != change.OldPath || file.Status != change.Status || file.IsBinary != change.IsBinary {
					t.Fatalf("%q range patch = %#v, err = %v", change.Path, file, err)
				}
				if change.IsBinary {
					if file.Raw != "" || len(file.Hunks) != 0 {
						t.Fatalf("binary file rendered a text patch: %#v", file)
					}
					continue
				}
				if len(file.Hunks) != 1 || strings.Contains(file.Raw, "worktree only") {
					t.Fatalf("expected a commit hunk for %q: %#v", change.Path, file)
				}
				if change.Status == "R" && (!strings.Contains(file.Raw, removedLine) || !strings.Contains(file.Raw, addedLine) ||
					len(file.Hunks[0].Lines[0].Tokens) == 0) {
					t.Fatalf("expected a highlighted directional rename patch: %#v", file)
				}
			}
		})
	}
	if changes, err := service.GetRangeDiff(t.Context(), repo, "main", left); err != nil || len(changes) != 0 {
		t.Fatalf("same commit changes = %#v, err = %v", changes, err)
	}
}

func TestRangeFileDiffLimits(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Diff.MaxFileBytes = 512
	cfg.Diff.MaxFileLines = 20
	repo, git, service := testRepo(t, cfg)
	git("commit", "--allow-empty", "-m", "base")
	writeFile(t, repo, "many-lines.txt", strings.Repeat("x\n", 40))
	writeFile(t, repo, "long-line.txt", strings.Repeat("x", 64*1024)+"\n")
	git("add", ".")
	git("commit", "-m", "large files")
	for _, name := range []string{"many-lines.txt", "long-line.txt"} {
		collapsed, err := service.GetRangeFileDiff(t.Context(), repo, "HEAD^", "HEAD", name, DiffOptions{})
		if err != nil || !collapsed.TooLarge || !collapsed.Truncated || collapsed.Raw != "" || len(collapsed.Hunks) != 0 {
			t.Fatalf("collapsed %s = %#v, err = %v", name, collapsed, err)
		}
		forced, err := service.GetRangeFileDiff(t.Context(), repo, "HEAD^", "HEAD", name, DiffOptions{Force: true})
		if err != nil || forced.TooLarge || forced.Truncated || len(forced.Hunks) != 1 ||
			collapsed.FileBytes != int64(len(forced.Raw)) || collapsed.TotalLines != forced.TotalLines {
			t.Fatalf("forced %s has %d hunks (%v), size %d/%d vs %d/%d",
				name, len(forced.Hunks), err, collapsed.FileBytes, collapsed.TotalLines, forced.FileBytes, forced.TotalLines)
		}
	}
}

func TestRangeDiffRejectsInvalidInputs(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)
	git("commit", "--allow-empty", "-m", "base")
	for _, ref := range []string{"", " ", "--", "--no-index", "\x00", "missing-ref", "HEAD...HEAD", "HEAD^{tree}"} {
		for _, refs := range [][2]string{{ref, "HEAD"}, {"HEAD", ref}} {
			if _, err := service.GetRangeDiff(t.Context(), repo, refs[0], refs[1]); err == nil {
				t.Errorf("range diff accepted %q", refs)
			}
			if _, err := service.GetRangeFileDiff(t.Context(), repo, refs[0], refs[1], "file.txt", DiffOptions{}); err == nil {
				t.Errorf("range file diff accepted %q", refs)
			}
		}
	}
	for _, path := range []string{"", "../file.txt", filepath.Join(repo, "file.txt"), ".git/config", "file\x00.txt"} {
		if _, err := service.GetRangeFileDiff(t.Context(), repo, "HEAD", "HEAD", path, DiffOptions{}); err == nil {
			t.Errorf("range file diff accepted path %q", path)
		}
	}
}

func TestGetFileDiffDeleteModifyConflicts(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	writeFile(t, repo, "uu.txt", "base uu\n")
	writeFile(t, repo, "du.txt", "base du\n")
	writeFile(t, repo, "ud.txt", "base ud\n")
	git("add", ".")
	git("commit", "-m", "base")

	git("switch", "-c", "side")
	writeFile(t, repo, "uu.txt", "side uu\n")
	writeFile(t, repo, "du.txt", "side du modified\n")
	git("rm", "ud.txt")
	git("add", "-A")
	git("commit", "-m", "side")

	git("switch", "main")
	writeFile(t, repo, "uu.txt", "main uu\n")
	git("rm", "du.txt")
	writeFile(t, repo, "ud.txt", "main ud modified\n")
	git("add", "-A")
	git("commit", "-m", "main")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	for _, name := range []string{"uu.txt", "du.txt", "ud.txt"} {
		got, err := service.GetFileDiff(t.Context(), repo, name, DiffOptions{KnownStatus: "U", Highlight: true})
		if err != nil {
			t.Fatalf("GetFileDiff(%s) error: %v", name, err)
		}
		if got.Status != "U" || len(got.Hunks) == 0 {
			t.Fatalf("GetFileDiff(%s) = %+v, want Status=U and non-empty Hunks", name, got)
		}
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
	git("config", "core.autocrlf", "false")
	return repo, git, NewService(runner, cfg, highlight.NewDefault())
}

func writeFile(t *testing.T, repo, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, repo, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertChange(t *testing.T, changes []model.FileChange, want model.FileChange) {
	t.Helper()
	if !slices.Contains(changes, want) {
		t.Fatalf("missing %#v in %#v", want, changes)
	}
}
