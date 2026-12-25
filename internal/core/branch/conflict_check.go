package branch

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const (
	emptyTreeSHA1   = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	emptyTreeSHA256 = "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"

	maxRebasePreviewCommits     = 50
	maxRebaseCherryPickOntoScan = 200
)

// CheckConflicts predicts whether a merge, rebase, cherry-pick, or revert will
// succeed cleanly or produce conflicts without modifying the working tree,
// index, or repository object store.
func (s *Service) CheckConflicts(ctx context.Context, repoPath string, req model.ConflictCheckRequest) (model.ConflictCheckResult, error) {
	ctx = gitexec.WithNoAskPass(ctx)
	switch req.Kind {
	case model.ConflictCheckMerge:
		return s.checkMergeConflicts(ctx, repoPath, req.SourceRef, cmp.Or(req.TargetRef, "HEAD"))
	case model.ConflictCheckRebase:
		return s.checkRebaseConflicts(ctx, repoPath, cmp.Or(req.SourceRef, "HEAD"), req.TargetRef)
	case model.ConflictCheckCherryPick:
		return s.checkCommitConflicts(ctx, repoPath, cmp.Or(req.TargetRef, "HEAD"), req.CommitHash, false)
	case model.ConflictCheckRevert:
		return s.checkCommitConflicts(ctx, repoPath, cmp.Or(req.TargetRef, "HEAD"), req.CommitHash, true)
	default:
		return model.ConflictCheckResult{}, fmt.Errorf("unknown conflict check kind %q", req.Kind)
	}
}

func (s *Service) checkMergeConflicts(ctx context.Context, repoPath, sourceRef, targetRef string) (model.ConflictCheckResult, error) {
	sourceSHA, err := s.resolveCommitNoLock(ctx, repoPath, sourceRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	targetSHA, err := s.resolveCommitNoLock(ctx, repoPath, targetRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	if sourceSHA == targetSHA {
		return model.ConflictCheckResult{Status: model.ConflictCheckUpToDate, CanFastForward: true}, nil
	}
	if upToDate, err := s.isAncestor(ctx, repoPath, sourceSHA, targetSHA); err != nil {
		return model.ConflictCheckResult{}, err
	} else if upToDate {
		return model.ConflictCheckResult{Status: model.ConflictCheckUpToDate, CanFastForward: true}, nil
	}
	if canFF, err := s.isAncestor(ctx, repoPath, targetSHA, sourceSHA); err != nil {
		return model.ConflictCheckResult{}, err
	} else if canFF {
		return model.ConflictCheckResult{Status: model.ConflictCheckClean, CanFastForward: true}, nil
	}

	env, cleanup := s.scratchObjectEnv(ctx, repoPath)
	defer cleanup()

	_, files, status, reason, err := s.runMergeTree(ctx, repoPath, env, "", targetSHA, sourceSHA)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	return model.ConflictCheckResult{
		Status:        status,
		ConflictFiles: files,
		Reason:        reason,
	}, nil
}

func (s *Service) checkRebaseConflicts(ctx context.Context, repoPath, sourceRef, ontoRef string) (model.ConflictCheckResult, error) {
	sourceSHA, err := s.resolveCommitNoLock(ctx, repoPath, sourceRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	ontoSHA, err := s.resolveCommitNoLock(ctx, repoPath, ontoRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	if sourceSHA == ontoSHA {
		return model.ConflictCheckResult{Status: model.ConflictCheckUpToDate, CanFastForward: true}, nil
	}
	if upToDate, err := s.isAncestor(ctx, repoPath, ontoSHA, sourceSHA); err != nil {
		return model.ConflictCheckResult{}, err
	} else if upToDate {
		return model.ConflictCheckResult{Status: model.ConflictCheckUpToDate, CanFastForward: true}, nil
	}
	if canFF, err := s.isAncestor(ctx, repoPath, sourceSHA, ontoSHA); err != nil {
		return model.ConflictCheckResult{}, err
	} else if canFF {
		return model.ConflictCheckResult{Status: model.ConflictCheckClean, CanFastForward: true}, nil
	}

	commits, tooMany, err := s.rebaseReplayCommits(ctx, repoPath, ontoSHA, sourceSHA)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	if tooMany {
		return model.ConflictCheckResult{
			Status: model.ConflictCheckUnavailable,
			Reason: fmt.Sprintf("Too many commits (>%d) to preview", maxRebasePreviewCommits),
		}, nil
	}
	if len(commits) == 0 {
		return model.ConflictCheckResult{Status: model.ConflictCheckClean}, nil
	}

	env, cleanup := s.scratchObjectEnv(ctx, repoPath)
	defer cleanup()

	curTree := ontoSHA
	for _, c := range commits {
		base := c.parent
		if base == "" {
			base = emptyTreeForOID(c.sha)
		}
		nextTree, files, status, reason, err := s.runMergeTree(ctx, repoPath, env, base, curTree, c.sha)
		if err != nil {
			return model.ConflictCheckResult{}, err
		}
		switch status {
		case model.ConflictCheckConflict:
			return model.ConflictCheckResult{
				Status:         model.ConflictCheckConflict,
				CommitCount:    len(commits),
				ConflictCommit: c.sha[:min(7, len(c.sha))],
				ConflictFiles:  files,
			}, nil
		case model.ConflictCheckUnavailable:
			return model.ConflictCheckResult{
				Status:      model.ConflictCheckUnavailable,
				CommitCount: len(commits),
				Reason:      reason,
			}, nil
		}
		if nextTree == "" {
			return model.ConflictCheckResult{Status: model.ConflictCheckUnavailable, CommitCount: len(commits)}, nil
		}
		curTree = nextTree
	}

	return model.ConflictCheckResult{
		Status:      model.ConflictCheckClean,
		CommitCount: len(commits),
	}, nil
}

func (s *Service) checkCommitConflicts(ctx context.Context, repoPath, targetRef, commitRef string, revert bool) (model.ConflictCheckResult, error) {
	targetSHA, err := s.resolveCommitNoLock(ctx, repoPath, targetRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	commitSHA, err := s.resolveCommitNoLock(ctx, repoPath, commitRef)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	parents, err := s.commitParents(ctx, repoPath, commitSHA)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	if len(parents) > 1 {
		return model.ConflictCheckResult{
			Status: model.ConflictCheckUnavailable,
			Reason: "Merge commits cannot be previewed without a mainline parent",
		}, nil
	}
	parent := emptyTreeForOID(commitSHA)
	if len(parents) == 1 {
		parent = parents[0]
	}

	env, cleanup := s.scratchObjectEnv(ctx, repoPath)
	defer cleanup()

	base, theirs := parent, commitSHA
	if revert {
		base, theirs = commitSHA, parent
	}
	_, files, status, reason, err := s.runMergeTree(ctx, repoPath, env, base, targetSHA, theirs)
	if err != nil {
		return model.ConflictCheckResult{}, err
	}
	return model.ConflictCheckResult{
		Status:        status,
		ConflictFiles: files,
		Reason:        reason,
	}, nil
}

type replayCommit struct {
	sha    string
	parent string
}

func (s *Service) rebaseReplayCommits(ctx context.Context, repoPath, ontoSHA, sourceSHA string) ([]replayCommit, bool, error) {
	boundArgs := []string{"--no-optional-locks", "rev-list", fmt.Sprintf("--max-count=%d", maxRebasePreviewCommits+1), "--reverse", "--topo-order", "--no-merges", "--parents", ontoSHA + ".." + sourceSHA}
	lines, err := s.runner.RunLines(ctx, repoPath, boundArgs...)
	if err != nil {
		return nil, false, err
	}
	if len(lines) > maxRebasePreviewCommits {
		return nil, true, nil
	}
	if len(lines) == 0 {
		return nil, false, nil
	}

	// Only pay for --cherry-pick patch-id matching when the onto side is modest.
	// shortcut: if onto has >200 commits since the merge-base, already-cherry-picked commits are not filtered.
	ontoProbe, ontoErr := s.runner.RunLines(ctx, repoPath, "--no-optional-locks", "rev-list", fmt.Sprintf("--max-count=%d", maxRebaseCherryPickOntoScan+1), "--no-merges", sourceSHA+".."+ontoSHA)
	if ontoErr == nil && len(ontoProbe) <= maxRebaseCherryPickOntoScan {
		if cherryLines, cpErr := s.runner.RunLines(ctx, repoPath, "--no-optional-locks", "rev-list", "--reverse", "--topo-order", "--no-merges", "--cherry-pick", "--right-only", "--parents", ontoSHA+"..."+sourceSHA); cpErr == nil {
			lines = cherryLines
		}
	}

	commits := make([]replayCommit, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 || !isHexCommitSHA(fields[0]) {
			continue
		}
		var parent string
		if len(fields) >= 2 && isHexCommitSHA(fields[1]) {
			parent = fields[1]
		}
		commits = append(commits, replayCommit{sha: fields[0], parent: parent})
	}
	return commits, false, nil
}

func (s *Service) resolveCommitNoLock(ctx context.Context, repoPath, ref string) (string, error) {
	if err := validateRef(ref); err != nil {
		return "", err
	}
	raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	hash := strings.TrimSpace(raw)
	if err != nil || !isHexCommitSHA(hash) {
		if err != nil {
			return "", fmt.Errorf("resolve commit %q: %w", ref, err)
		}
		return "", fmt.Errorf("resolve commit %q: invalid object id %q", ref, hash)
	}
	return hash, nil
}

func (s *Service) isAncestor(ctx context.Context, repoPath, ancestor, descendant string) (bool, error) {
	_, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) && gitErr.ExitCode == 1 {
		return false, nil
	}
	return false, err
}

func (s *Service) commitParents(ctx context.Context, repoPath, commitSHA string) ([]string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "rev-list", "--parents", "-n", "1", commitSHA)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) <= 1 {
		return nil, nil
	}
	return fields[1:], nil
}

func (s *Service) runMergeTree(ctx context.Context, repoPath string, env []string, mergeBase, branch1, branch2 string) (treeOID string, files []string, status model.ConflictCheckStatus, reason string, err error) {
	args := []string{"--no-optional-locks", "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z"}
	if mergeBase != "" {
		args = append(args, "--merge-base="+mergeBase)
	}
	args = append(args, branch1, branch2)

	raw, runErr := s.runner.RunBytesWithEnv(ctx, repoPath, env, args...)
	if runErr == nil {
		treeOID, _ = parseMergeTreeZ(raw)
		return treeOID, nil, model.ConflictCheckClean, "", nil
	}
	var gitErr *gitexec.GitError
	if !errors.As(runErr, &gitErr) {
		return "", nil, "", "", runErr
	}
	switch gitErr.ExitCode {
	case 1:
		treeOID, files = parseMergeTreeZ(raw)
		return treeOID, files, model.ConflictCheckConflict, "", nil
	case 129:
		// Git < 2.38 lacks merge-tree --write-tree; Git < 2.40 lacks --merge-base.
		return "", nil, model.ConflictCheckUnavailable, "", nil
	case 128:
		if strings.Contains(strings.ToLower(gitErr.Stderr), "unrelated histories") {
			return "", nil, model.ConflictCheckUnavailable, "Branches have unrelated histories", nil
		}
	}
	return "", nil, "", "", runErr
}

func parseMergeTreeZ(raw []byte) (string, []string) {
	if len(raw) == 0 {
		return "", nil
	}
	parts := bytes.Split(raw, []byte{0})
	tree := strings.TrimSpace(string(parts[0]))
	if !isHexCommitSHA(tree) {
		tree = ""
	}
	if len(parts) <= 1 {
		return tree, nil
	}
	seen := make(map[string]struct{}, len(parts)-1)
	var files []string
	for _, entry := range parts[1:] {
		if len(entry) == 0 {
			// Empty NUL-terminated record marks end of the conflicted file list.
			break
		}
		path := string(entry)
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}
		files = append(files, path)
	}
	return tree, files
}

func emptyTreeForOID(oid string) string {
	if len(oid) == 64 {
		return emptyTreeSHA256
	}
	return emptyTreeSHA1
}

// scratchObjectEnv directs git merge-tree's temporary objects into a throwaway
// directory while reading real objects from the repository's common object store.
func (s *Service) scratchObjectEnv(ctx context.Context, repoPath string) ([]string, func()) {
	commonDir, ok := gitexec.ResolveCommonDir(repoPath)
	if !ok {
		raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "rev-parse", "--git-common-dir")
		if err != nil {
			return nil, func() {}
		}
		dir := strings.TrimSpace(raw)
		if dir == "" {
			return nil, func() {}
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(repoPath, dir)
		}
		commonDir = filepath.Clean(dir)
	}
	objDir := filepath.Join(commonDir, "objects")
	if st, err := os.Stat(objDir); err != nil || !st.IsDir() {
		return nil, func() {}
	}
	tmpDir, err := os.MkdirTemp("", "grove-merge-check-*")
	if err != nil {
		return nil, func() {}
	}
	env := []string{
		"GIT_OBJECT_DIRECTORY=" + tmpDir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteGitAlternateDir(objDir),
	}
	return env, func() { _ = os.RemoveAll(tmpDir) }
}

func quoteGitAlternateDir(dir string) string {
	sep := string(os.PathListSeparator)
	if !strings.ContainsAny(dir, sep+"\"") {
		return dir
	}
	escaped := strings.ReplaceAll(dir, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}
