package branch

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func countGitObjects(t *testing.T, repoPath string) int {
	t.Helper()
	objDir := filepath.Join(repoPath, ".git", "objects")
	count := 0
	err := filepath.WalkDir(objDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk objects: %v", err)
	}
	return count
}

func writeTestFile(t *testing.T, repo, rel, content string) {
	t.Helper()
	full := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckConflictsMerge(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx := t.Context()
	repo := f.repo()

	// Base commit on main.
	writeTestFile(t, repo, "shared.txt", "line1\nline2\n")
	writeTestFile(t, repo, "dir with space/file.txt", "orig\n")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "-m", "base")

	// Linear fast-forward branch.
	f.git(repo, "checkout", "-b", "ff-branch")
	writeTestFile(t, repo, "ff.txt", "ff\n")
	f.git(repo, "add", "ff.txt")
	f.git(repo, "commit", "-m", "ff commit")

	// Diverged main commit.
	f.git(repo, "checkout", "main")
	writeTestFile(t, repo, "shared.txt", "main-change\nline2\n")
	writeTestFile(t, repo, "dir with space/file.txt", "main-space\n")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "-m", "main diverge")

	// Diverged clean branch (modifies a disjoint file).
	f.git(repo, "checkout", "-b", "clean-branch", "HEAD~1")
	writeTestFile(t, repo, "other.txt", "other\n")
	f.git(repo, "add", "other.txt")
	f.git(repo, "commit", "-m", "clean change")

	// Diverged conflicting branch (modifies shared.txt and path with spaces).
	f.git(repo, "checkout", "-b", "conflict-branch", "main~1")
	writeTestFile(t, repo, "shared.txt", "conflict-change\nline2\n")
	writeTestFile(t, repo, "dir with space/file.txt", "branch-space\n")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "-m", "conflict change")

	// Unrelated orphan branch.
	f.git(repo, "checkout", "--orphan", "orphan")
	f.git(repo, "rm", "-rf", ".")
	writeTestFile(t, repo, "orphan.txt", "orphan\n")
	f.git(repo, "add", "orphan.txt")
	f.git(repo, "commit", "-m", "orphan")

	f.git(repo, "checkout", "main")
	beforeObjs := countGitObjects(t, repo)

	// 1. Already up to date (ancestor into main).
	res, err := f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "main~1",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("up-to-date check: %v", err)
	}
	if res.Status != model.ConflictCheckUpToDate || !res.CanFastForward {
		t.Fatalf("up-to-date = %+v, want UpToDate + CanFastForward", res)
	}

	// 2. Fast-forwardable (ff-branch into main~1).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "ff-branch",
		TargetRef: "main~1",
	})
	if err != nil {
		t.Fatalf("ff check: %v", err)
	}
	if res.Status != model.ConflictCheckClean || !res.CanFastForward {
		t.Fatalf("ff = %+v, want Clean + CanFastForward", res)
	}

	// 3. Clean 3-way merge (clean-branch into main).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "clean-branch",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("clean merge check: %v", err)
	}
	if res.Status != model.ConflictCheckClean || res.CanFastForward || len(res.ConflictFiles) != 0 {
		t.Fatalf("clean merge = %+v, want Clean without CanFastForward", res)
	}

	// 4. Conflicting 3-way merge (conflict-branch into main).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "conflict-branch",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("conflict merge check: %v", err)
	}
	if res.Status != model.ConflictCheckConflict || res.CanFastForward {
		t.Fatalf("conflict merge = %+v, want Conflict", res)
	}
	for _, want := range []string{"shared.txt", "dir with space/file.txt"} {
		if !slices.Contains(res.ConflictFiles, want) {
			t.Fatalf("conflict files = %v, missing %q", res.ConflictFiles, want)
		}
	}

	// 5. Unrelated histories degrade gracefully to Unavailable with reason.
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "orphan",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("unrelated merge check: %v", err)
	}
	if res.Status != model.ConflictCheckUnavailable || !strings.Contains(strings.ToLower(res.Reason), "unrelated") {
		t.Fatalf("unrelated merge = %+v, want Unavailable (unrelated histories)", res)
	}

	// Verify scratch object dir prevented any .git/objects pollution.
	if afterObjs := countGitObjects(t, repo); afterObjs != beforeObjs {
		t.Fatalf(".git/objects grew from %d to %d during dry-run checks", beforeObjs, afterObjs)
	}
}

func TestCheckConflictsRebase(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx := t.Context()
	repo := f.repo()

	writeTestFile(t, repo, "a.txt", "v1\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "base")

	// Main modifies a.txt.
	writeTestFile(t, repo, "a.txt", "main-v2\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "main edit")

	// Branch 1: clean multi-commit rebase.
	f.git(repo, "checkout", "-b", "clean-rebase", "HEAD~1")
	writeTestFile(t, repo, "b.txt", "b1\n")
	f.git(repo, "add", "b.txt")
	f.git(repo, "commit", "-m", "b1")
	writeTestFile(t, repo, "b.txt", "b1\nb2\n")
	f.git(repo, "add", "b.txt")
	f.git(repo, "commit", "-m", "b2")

	// Branch 2: intermediate commit conflicts even though final tip matches base.
	f.git(repo, "checkout", "-b", "intermediate-conflict", "main~1")
	writeTestFile(t, repo, "a.txt", "conflict-mid\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "mid conflict")
	midSHA := f.git(repo, "rev-parse", "--short=7", "HEAD")
	writeTestFile(t, repo, "a.txt", "v1\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "revert mid")

	// Branch 3: behind main (fast-forward rebase).
	f.git(repo, "branch", "behind", "main~1")

	f.git(repo, "checkout", "main")
	beforeObjs := countGitObjects(t, repo)

	// 1. Already up to date (rebase main onto main~1).
	res, err := f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckRebase,
		SourceRef: "main",
		TargetRef: "main~1",
	})
	if err != nil {
		t.Fatalf("rebase up-to-date: %v", err)
	}
	if res.Status != model.ConflictCheckUpToDate {
		t.Fatalf("rebase up-to-date = %+v, want UpToDate", res)
	}

	// 2. Fast-forward rebase (behind onto main).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckRebase,
		SourceRef: "behind",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("rebase ff: %v", err)
	}
	if res.Status != model.ConflictCheckClean || !res.CanFastForward {
		t.Fatalf("rebase ff = %+v, want Clean + CanFastForward", res)
	}

	// 3. Clean multi-commit rebase.
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckRebase,
		SourceRef: "clean-rebase",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("clean rebase: %v", err)
	}
	if res.Status != model.ConflictCheckClean || res.CommitCount != 2 {
		t.Fatalf("clean rebase = %+v, want Clean with CommitCount=2", res)
	}

	// 4. Intermediate-commit conflict (tips would merge cleanly, but rebase conflicts on commit 1).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckRebase,
		SourceRef: "intermediate-conflict",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("intermediate conflict rebase: %v", err)
	}
	if res.Status != model.ConflictCheckConflict || res.ConflictCommit != midSHA || !slices.Contains(res.ConflictFiles, "a.txt") {
		t.Fatalf("intermediate conflict = %+v, want Conflict at %s on a.txt", res, midSHA)
	}
	if afterObjs := countGitObjects(t, repo); afterObjs != beforeObjs {
		t.Fatalf(".git/objects grew from %d to %d during rebase checks", beforeObjs, afterObjs)
	}

	// 5. Commit cap (>maxRebasePreviewCommits) returns Unavailable instead of scanning unbounded history.
	f.git(repo, "checkout", "-b", "many-commits", "main~1")
	for i := 0; i < maxRebasePreviewCommits+2; i++ {
		writeTestFile(t, repo, "seq.txt", fmt.Sprintf("%d\n", i))
		f.git(repo, "add", "seq.txt")
		f.git(repo, "commit", "-m", fmt.Sprintf("c%d", i))
	}
	f.git(repo, "checkout", "main")
	beforeCapObjs := countGitObjects(t, repo)
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckRebase,
		SourceRef: "many-commits",
		TargetRef: "main",
	})
	if err != nil {
		t.Fatalf("many commits rebase: %v", err)
	}
	if res.Status != model.ConflictCheckUnavailable || res.Reason == "" {
		t.Fatalf("many commits = %+v, want Unavailable with reason", res)
	}
	if afterCapObjs := countGitObjects(t, repo); afterCapObjs != beforeCapObjs {
		t.Fatalf(".git/objects grew from %d to %d", beforeCapObjs, afterCapObjs)
	}
}

func TestCheckConflictsCherryPickAndRevert(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	ctx := t.Context()
	repo := f.repo()

	rootSHA := f.head(repo)
	writeTestFile(t, repo, "a.txt", "base\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "base a")
	baseA := f.head(repo)

	writeTestFile(t, repo, "a.txt", "main-v2\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "main v2")
	mainV2 := f.head(repo)

	f.git(repo, "checkout", "-b", "side", baseA)
	writeTestFile(t, repo, "clean.txt", "clean\n")
	f.git(repo, "add", "clean.txt")
	f.git(repo, "commit", "-m", "side clean")
	sideClean := f.head(repo)

	writeTestFile(t, repo, "a.txt", "side-conflict\n")
	f.git(repo, "add", "a.txt")
	f.git(repo, "commit", "-m", "side conflict")
	sideConflict := f.head(repo)

	// Create a merge commit on main to verify merge-commit handling.
	f.git(repo, "checkout", "main")
	f.git(repo, "merge", "--no-ff", "--no-edit", sideClean)
	mergeCommit := f.head(repo)

	// Reset main back to mainV2 for cherry-pick and revert checks.
	f.git(repo, "reset", "--hard", mainV2)

	// 1. Clean cherry-pick.
	res, err := f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckCherryPick,
		CommitHash: sideClean,
	})
	if err != nil || res.Status != model.ConflictCheckClean {
		t.Fatalf("clean cherry-pick = %+v, err=%v", res, err)
	}

	// 2. Conflicting cherry-pick.
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckCherryPick,
		CommitHash: sideConflict,
	})
	if err != nil || res.Status != model.ConflictCheckConflict || !slices.Contains(res.ConflictFiles, "a.txt") {
		t.Fatalf("conflict cherry-pick = %+v, err=%v", res, err)
	}

	// 3. Clean revert (reverting HEAD commit mainV2).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckRevert,
		CommitHash: mainV2,
	})
	if err != nil || res.Status != model.ConflictCheckClean {
		t.Fatalf("clean revert = %+v, err=%v", res, err)
	}

	// 4. Conflicting revert (reverting baseA after mainV2 modified a.txt).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckRevert,
		CommitHash: baseA,
	})
	if err != nil || res.Status != model.ConflictCheckConflict || !slices.Contains(res.ConflictFiles, "a.txt") {
		t.Fatalf("conflict revert = %+v, err=%v", res, err)
	}

	// 5. Root commit revert (clean on unchanged root file).
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckRevert,
		CommitHash: rootSHA,
	})
	if err != nil || res.Status != model.ConflictCheckClean {
		t.Fatalf("root revert = %+v, err=%v", res, err)
	}

	// 6. Merge commit returns Unavailable with explanation.
	res, err = f.service.CheckConflicts(ctx, repo, model.ConflictCheckRequest{
		Kind:       model.ConflictCheckCherryPick,
		CommitHash: mergeCommit,
	})
	if err != nil || res.Status != model.ConflictCheckUnavailable || res.Reason == "" {
		t.Fatalf("merge commit cherry-pick = %+v, err=%v", res, err)
	}

	// 7. Linked worktree works without error.
	wtPath := filepath.Join(t.TempDir(), "wt")
	f.git(repo, "worktree", "add", wtPath, "side")
	res, err = f.service.CheckConflicts(ctx, wtPath, model.ConflictCheckRequest{
		Kind:      model.ConflictCheckMerge,
		SourceRef: "main",
		TargetRef: "HEAD",
	})
	if err != nil || res.Status != model.ConflictCheckConflict || !slices.Contains(res.ConflictFiles, "a.txt") {
		t.Fatalf("linked worktree merge check = %+v, err=%v", res, err)
	}
}
