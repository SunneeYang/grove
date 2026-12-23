package branch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

type Service struct {
	runner *gitexec.Runner
	bus    *eventbus.Bus
}

const OpCherryPick = model.OpCherryPick

var (
	ErrBranchNotMerged  = errors.New("branch is not fully merged")
	ErrDirtyWorkingTree = errors.New("working tree must be clean before switching branches")
)

func NewService(runner *gitexec.Runner, bus *eventbus.Bus) *Service {
	return &Service{runner: runner, bus: bus}
}

func (s *Service) ListBranches(ctx context.Context, repoPath string) ([]model.BranchInfo, error) {
	const format = "--format=%(refname)%00%(refname:short)%00%(HEAD)%00%(upstream:short)%00%(upstream:track)%00%(objectname:short)%00%(symref)%00%(upstream)%00%(subject)"
	lines, err := s.runner.RunLines(ctx, repoPath, "for-each-ref", format, "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	branches := make([]model.BranchInfo, 0, len(lines))
	for _, line := range lines {
		fields := strings.SplitN(line, "\x00", 9)
		if len(fields) != 9 {
			return nil, fmt.Errorf("incomplete Git branch record")
		}
		remote := strings.HasPrefix(fields[0], "refs/remotes/")
		if remote && fields[6] != "" && strings.HasSuffix(fields[0], "/HEAD") {
			continue
		}
		info := model.BranchInfo{
			FullRef: fields[0], Name: fields[1], IsCurrent: fields[2] == "*", Upstream: fields[3],
			IsRemote: remote, HeadSHA: fields[5], UpstreamRef: fields[7], LastCommit: fields[8],
		}
		if remote && strings.HasSuffix(info.FullRef, "/HEAD") {
			info.Name = strings.TrimPrefix(info.FullRef, "refs/remotes/")
		}
		for _, track := range strings.Split(strings.Trim(fields[4], "[]"), ", ") {
			direction, count, _ := strings.Cut(track, " ")
			switch direction {
			case "ahead":
				info.Ahead, _ = strconv.Atoi(count)
			case "behind":
				info.Behind, _ = strconv.Atoi(count)
			}
		}
		branches = append(branches, info)
	}
	slices.SortFunc(branches, func(a, b model.BranchInfo) int {
		if a.IsCurrent != b.IsCurrent {
			if a.IsCurrent {
				return -1
			}
			return 1
		}
		if a.IsRemote != b.IsRemote {
			if a.IsRemote {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return branches, nil
}

func (s *Service) ListTags(ctx context.Context, repoPath string, limit int) ([]model.TagInfo, error) {
	if limit <= 0 {
		limit = 100
	}
	const format = "--format=%(refname:short)%00%(objectname:short)%00%(creatordate:iso-strict)%00%(subject)"
	lines, err := s.runner.RunLines(ctx, repoPath, "for-each-ref", "--sort=-creatordate",
		"--count="+strconv.Itoa(limit), format, "refs/tags")
	if err != nil {
		return nil, err
	}
	tags := make([]model.TagInfo, 0, len(lines))
	for _, line := range lines {
		fields := strings.SplitN(line, "\x00", 4)
		if len(fields) != 4 {
			return nil, fmt.Errorf("incomplete Git tag record")
		}
		tag := model.TagInfo{Name: fields[0], HeadSHA: fields[1], Subject: fields[3]}
		if fields[2] != "" {
			tag.Date, err = time.Parse(time.RFC3339, fields[2])
			if err != nil {
				return nil, fmt.Errorf("parse date for tag %s: %w", tag.Name, err)
			}
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

// InProgressOperation checks marker files under the Git directory without spawning
// a subprocess. It requires repoPath to have a standard .git directory or gitdir file.
func (s *Service) InProgressOperation(ctx context.Context, repoPath string) (model.RepoOperationState, error) {
	state, _, _, err := s.inProgressOperation(ctx, repoPath, false, false)
	return state, err
}

func (s *Service) OperationState(ctx context.Context, repoPath string) (model.RepoOperationState, error) {
	state, _, err := s.operationState(ctx, repoPath, false)
	return state, err
}

type RebaseProgress struct {
	Step, Total int
}

func (s *Service) OperationStateWithProgress(ctx context.Context, repoPath string) (model.RepoOperationState, RebaseProgress, error) {
	return s.operationState(ctx, repoPath, true)
}

func (s *Service) inProgressOperation(ctx context.Context, repoPath string, includeProgress, allowSubprocess bool) (model.RepoOperationState, RebaseProgress, string, error) {
	var state model.RepoOperationState
	var progress RebaseProgress
	var currentFullSHA string
	if err := ctx.Err(); err != nil {
		return state, progress, "", err
	}
	var gitDir string
	if allowSubprocess {
		var err error
		gitDir, err = s.resolveGitDir(ctx, repoPath)
		if err != nil {
			return state, progress, "", err
		}
	} else {
		var ok bool
		gitDir, ok = resolveGitDirReadOnly(repoPath)
		if !ok {
			return state, progress, "", fmt.Errorf("cannot resolve git directory for %q without subprocess", repoPath)
		}
	}
	for _, marker := range []struct {
		name string
		kind model.RepoOperationKind
	}{
		// A rebase can itself be resolving a merge.
		{"rebase-merge", model.OpRebase},
		{"rebase-apply", model.OpRebase},
		{"MERGE_HEAD", model.OpMerge},
		{"CHERRY_PICK_HEAD", model.OpCherryPick},
		{"REVERT_HEAD", model.OpRevert},
	} {
		if _, err := os.Stat(filepath.Join(gitDir, marker.name)); err == nil {
			state.Kind, state.InProgress = marker.kind, true
			switch marker.kind {
			case model.OpRebase:
				if includeProgress {
					step, total := "msgnum", "end"
					if marker.name == "rebase-apply" {
						step, total = "next", "last"
					}
					progress.Step = readRebaseNumber(gitDir, marker.name, step)
					progress.Total = readRebaseNumber(gitDir, marker.name, total)
				}
				if headName := readGitFirstLine(filepath.Join(gitDir, marker.name, "head-name")); headName != "" {
					state.HeadName = strings.TrimPrefix(headName, "refs/heads/")
				}
				if onto := readGitFirstLine(filepath.Join(gitDir, marker.name, "onto")); isHexCommitSHA(onto) {
					state.OntoSHA = shortCommitSHA(onto)
				}
				stoppedFile := "stopped-sha"
				if marker.name == "rebase-apply" {
					stoppedFile = "original-commit"
				}
				if cur := readGitFirstLine(filepath.Join(gitDir, marker.name, stoppedFile)); isHexCommitSHA(cur) {
					currentFullSHA = cur
					state.CurrentSHA = shortCommitSHA(cur)
				}
				if state.OntoSHA != "" {
					state.OursLabel = "HEAD (onto " + state.OntoSHA + ")"
				} else {
					state.OursLabel = "HEAD"
				}
				if state.CurrentSHA != "" {
					state.TheirsLabel = state.CurrentSHA + " (replayed)"
				} else {
					state.TheirsLabel = "Replayed commit"
				}
			case model.OpMerge:
				if cur := readGitFirstLine(filepath.Join(gitDir, "MERGE_HEAD")); isHexCommitSHA(cur) {
					currentFullSHA = cur
					state.CurrentSHA = shortCommitSHA(cur)
				}
				if branch := readCurrentBranchFromGitDir(gitDir); branch != "" {
					state.OursLabel = "HEAD (" + branch + ")"
				} else {
					state.OursLabel = "HEAD"
				}
				if state.CurrentSHA != "" {
					state.TheirsLabel = state.CurrentSHA + " (incoming)"
				} else {
					state.TheirsLabel = "Incoming"
				}
			case model.OpCherryPick:
				if cur := readGitFirstLine(filepath.Join(gitDir, "CHERRY_PICK_HEAD")); isHexCommitSHA(cur) {
					currentFullSHA = cur
					state.CurrentSHA = shortCommitSHA(cur)
				}
				state.OursLabel = "HEAD"
				if state.CurrentSHA != "" {
					state.TheirsLabel = state.CurrentSHA + " (cherry-pick)"
				} else {
					state.TheirsLabel = "Cherry-pick"
				}
			case model.OpRevert:
				if cur := readGitFirstLine(filepath.Join(gitDir, "REVERT_HEAD")); isHexCommitSHA(cur) {
					currentFullSHA = cur
					state.CurrentSHA = shortCommitSHA(cur)
				}
				state.OursLabel = "HEAD"
				if state.CurrentSHA != "" {
					state.TheirsLabel = "Parent of " + state.CurrentSHA + " (revert)"
				} else {
					state.TheirsLabel = "Reverted state"
				}
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return state, progress, "", err
		}
	}
	return state, progress, currentFullSHA, nil
}

func (s *Service) operationState(ctx context.Context, repoPath string, includeProgress bool) (model.RepoOperationState, RebaseProgress, error) {
	state, progress, currentFullSHA, err := s.inProgressOperation(ctx, repoPath, includeProgress, true)
	if err != nil {
		return state, progress, err
	}
	raw, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "ls-files", "--unmerged", "--full-name", "-z")
	if err != nil {
		return state, progress, err
	}
	if conflicts := parseUnmergedFiles(raw); len(conflicts) > 0 {
		state.HasConflicts = true
		state.ConflictFiles = conflicts
		if !state.InProgress {
			state.OursLabel = "Current (Stage 2)"
			state.TheirsLabel = "Incoming (Stage 3)"
		}
	}
	if currentFullSHA != "" {
		if subject, subErr := s.runner.Run(ctx, repoPath, "--no-optional-locks", "log", "-1", "--format=%s", "--end-of-options", currentFullSHA); subErr == nil {
			state.CurrentSubject = strings.TrimRight(subject, "\r\n")
		}
	}
	return state, progress, nil
}

func readGitFirstLine(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(strings.TrimSuffix(line, "\r"))
}

func readCurrentBranchFromGitDir(gitDir string) string {
	line := readGitFirstLine(filepath.Join(gitDir, "HEAD"))
	if branch, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
		return branch
	}
	return ""
}

func isHexCommitSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func shortCommitSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func resolveGitDirReadOnly(repoPath string) (string, bool) {
	if repoPath == "" {
		return "", false
	}
	dotGit := filepath.Join(repoPath, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		if abs, err := filepath.Abs(dotGit); err == nil {
			return abs, true
		}
		return dotGit, true
	}
	if info.Mode().IsRegular() {
		if data, err := os.ReadFile(dotGit); err == nil {
			line, _, _ := strings.Cut(string(data), "\n")
			line = strings.TrimSuffix(line, "\r")
			if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
				target = strings.TrimSpace(target)
				if target != "" {
					if !filepath.IsAbs(target) {
						target = filepath.Join(repoPath, target)
					}
					target = filepath.Clean(target)
					if st, err := os.Stat(target); err == nil && st.IsDir() {
						if abs, err := filepath.Abs(target); err == nil {
							return abs, true
						}
						return target, true
					}
				}
			}
		}
	}
	return "", false
}

func (s *Service) resolveGitDir(ctx context.Context, repoPath string) (string, error) {
	if gitDir, ok := resolveGitDirReadOnly(repoPath); ok {
		return gitDir, nil
	}
	raw, err := s.runner.Run(ctx, repoPath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(raw, "\n"), nil
}

func parseUnmergedFiles(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var files []string
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, 0)
		var record []byte
		if end < 0 {
			record, raw = raw, nil
		} else {
			record, raw = raw[:end], raw[end+1:]
		}
		_, pathBytes, ok := bytes.Cut(record, []byte{'\t'})
		if !ok || len(pathBytes) == 0 {
			continue
		}
		path := string(pathBytes)
		if len(files) == 0 || files[len(files)-1] != path {
			files = append(files, path)
		}
	}
	return files
}

func readRebaseNumber(gitDir, marker, name string) int {
	value, err := os.ReadFile(filepath.Join(gitDir, marker, name))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(value)))
	return n
}

func (s *Service) Switch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "switch", Target: branchName}
	if err := validateRef(branchName); err != nil {
		return result, err
	}
	if local, explicit := strings.CutPrefix(branchName, "refs/heads/"); explicit {
		return s.run(ctx, repoPath, result, "switch", "--no-overwrite-ignore", "--", local)
	}
	remote, explicit := strings.CutPrefix(branchName, "refs/remotes/")
	if !explicit {
		remote = strings.TrimPrefix(remote, "remotes/")
	}
	if _, local, hasSlash := strings.Cut(remote, "/"); hasSlash {
		remoteRef := "refs/remotes/" + remote
		localRef := "refs/heads/" + local
		exactRef := "refs/heads/" + branchName
		refs, err := s.runner.RunLines(ctx, repoPath, "for-each-ref", "--format=%(refname)", exactRef, localRef, remoteRef)
		if err != nil {
			return result, err
		}
		if (explicit || !slices.Contains(refs, exactRef)) &&
			slices.Contains(refs, remoteRef) && !slices.Contains(refs, localRef) {
			return s.run(ctx, repoPath, result, "switch", "--no-overwrite-ignore", "--track", "--", remoteRef)
		}
	}
	return s.run(ctx, repoPath, result, "switch", "--no-overwrite-ignore", "--", branchName)
}

// CheckoutCommit switches to a commit without attaching HEAD to a branch.
func (s *Service) CheckoutCommit(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "checkout-commit", Target: targetRef}
	if err := validateRef(targetRef); err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "switch", "--detach", "--no-overwrite-ignore", "--", targetRef)
}

// StashAndSwitch saves local changes, including untracked files, before switching.
// The stash remains available after the switch attempt.
func (s *Service) StashAndSwitch(ctx context.Context, repoPath, targetRef string, detach bool) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "stash-and-switch", Target: targetRef}
	if err := validateRef(targetRef); err != nil {
		return result, err
	}
	switchTo := s.Switch
	if detach {
		switchTo = s.CheckoutCommit
	}
	dirty, err := s.workingTreeDirty(ctx, repoPath)
	if err != nil {
		return result, err
	}
	if !dirty {
		return switchTo(ctx, repoPath, targetRef)
	}
	message := "grove: auto-stash before switching to " + targetRef
	result.Output, err = s.runner.Run(ctx, repoPath, "stash", "push", "--include-untracked", "-m", message)
	if err != nil {
		return result, fmt.Errorf("automatic stash failed (see git stash list): %w", err)
	}
	// Git can report a successful stash while leaving submodule changes behind.
	dirty, err = s.workingTreeDirty(ctx, repoPath)
	if err != nil {
		return result, fmt.Errorf("check worktree after automatic stash (see git stash list): %w", err)
	}
	if dirty {
		return result, fmt.Errorf("automatic stash left local changes (see git stash list): %w", ErrDirtyWorkingTree)
	}
	result, err = switchTo(ctx, repoPath, targetRef)
	if err != nil {
		return result, fmt.Errorf("stash saved with message %q (see git stash list): %w", message, err)
	}
	return result, nil
}

// CreateBranch starts at HEAD when startPoint is empty.
func (s *Service) CreateBranch(ctx context.Context, repoPath, name, startPoint string, checkout bool) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "create-branch", Target: name}
	local, err := s.localBranchName(ctx, repoPath, name)
	if err != nil {
		return result, err
	}
	args := []string{"branch", "--", local}
	if checkout {
		args = []string{"switch", "-c", local, "--"}
	}
	if startPoint != "" {
		if err := validateRef(startPoint); err != nil {
			return result, err
		}
		args = append(args, startPoint)
	}
	return s.run(ctx, repoPath, result, args...)
}

func (s *Service) RenameBranch(ctx context.Context, repoPath, oldName, newName string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "rename-branch", Target: newName}
	oldLocal, err := s.localBranchName(ctx, repoPath, oldName)
	if err != nil {
		return result, err
	}
	newLocal, err := s.localBranchName(ctx, repoPath, newName)
	if err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "branch", "-m", "--", oldLocal, newLocal)
}

// MatchingRemoteBranch returns the remote-tracking ref (refs/remotes/<remote>/<name>)
// for a local branch, or "" when none matches target.Name. Upstreams pointing to a
// differently named branch (e.g. a feature branch created from origin/main) are ignored.
func MatchingRemoteBranch(target model.BranchInfo, branches []model.BranchInfo, defaultRemote string) string {
	if target.IsRemote || target.Name == "" || target.Name == "HEAD" {
		return ""
	}
	suffix := "/" + target.Name
	if rest, ok := strings.CutPrefix(target.UpstreamRef, "refs/remotes/"); ok {
		if remote, ok := strings.CutSuffix(rest, suffix); ok && remote != "" && !strings.Contains(remote, "/") {
			return target.UpstreamRef
		}
	}
	if defaultRemote == "" {
		defaultRemote = "origin"
	}
	preferred := "refs/remotes/" + defaultRemote + suffix
	var fallback string
	matches := 0
	for _, b := range branches {
		if !b.IsRemote {
			continue
		}
		if b.FullRef == preferred {
			return b.FullRef
		}
		rest, ok := strings.CutPrefix(b.FullRef, "refs/remotes/")
		if !ok {
			continue
		}
		if remote, ok := strings.CutSuffix(rest, suffix); ok && remote != "" && !strings.Contains(remote, "/") {
			fallback = b.FullRef
			matches++
		}
	}
	if matches == 1 {
		return fallback
	}
	return ""
}

func (s *Service) DeleteBranch(ctx context.Context, repoPath, name string, force bool, remoteRef string) (result model.BranchOpResult, err error) {
	result = model.BranchOpResult{Operation: "delete-branch", Target: name}
	local, err := s.localBranchName(ctx, repoPath, name)
	if err != nil {
		return result, err
	}
	current, err := s.currentBranch(ctx, repoPath)
	if err != nil {
		return result, err
	}
	ref := "refs/heads/" + local
	if current == ref {
		return result, fmt.Errorf("cannot delete the currently checked-out branch %q", local)
	}
	var remote, remoteHeadRef string
	if remoteRef != "" {
		// Resolve before local deletion because git branch -d/-D removes branch.<name> config.
		remote, remoteHeadRef, err = s.resolveRemoteBranch(ctx, repoPath, ref, remoteRef)
		if err != nil {
			return result, err
		}
	}
	defer func() { s.publishOperation(repoPath, err) }()
	flag := "-d"
	if force {
		flag = "-D"
	}
	result.Output, err = s.runner.Run(ctx, repoPath, "branch", flag, "--", local)
	deletedLocally := err == nil
	if err != nil {
		wrapped := fmt.Errorf("%s failed: %w", result.Operation, err)
		if !force && s.branchNotMerged(ctx, repoPath, ref) {
			return result, errors.Join(ErrBranchNotMerged, wrapped)
		}
		if remoteRef == "" {
			return result, wrapped
		}
		// A retry can complete a remote deletion after the local branch was removed.
		_, refErr := s.runner.Run(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
		var gitErr *gitexec.GitError
		if !errors.As(refErr, &gitErr) || gitErr.ExitCode != 1 || ctx.Err() != nil {
			return result, wrapped
		}
		err = nil
	}
	if remote != "" {
		var output string
		output, err = s.runner.Run(ctx, repoPath, "push", "--porcelain", "--no-follow-tags", "--", remote, ":"+remoteHeadRef)
		result.Output += output
		if err != nil {
			if deletedLocally {
				return result, fmt.Errorf("branch %q deleted locally, remote deletion failed: %w", local, err)
			}
			return result, fmt.Errorf("delete remote branch %q: %w", strings.TrimPrefix(remoteRef, "refs/remotes/"), err)
		}
	}
	return result, nil
}

func (s *Service) resolveRemoteBranch(ctx context.Context, repoPath, localRef, remoteRef string) (string, string, error) {
	rest, ok := strings.CutPrefix(remoteRef, "refs/remotes/")
	if !ok || rest == "" || strings.HasSuffix(rest, "/HEAD") {
		return "", "", fmt.Errorf("invalid remote branch %q", remoteRef)
	}
	raw, err := s.runner.Run(ctx, repoPath, "for-each-ref", "--format=%(upstream)%00%(upstream:remotename)%00%(upstream:remoteref)", localRef)
	if err == nil && raw != "" {
		upstream, tail, _ := strings.Cut(strings.TrimSuffix(raw, "\n"), "\x00")
		remote, dest, _ := strings.Cut(tail, "\x00")
		if upstream == remoteRef && remote != "" && remote != "." && strings.HasPrefix(dest, "refs/heads/") {
			return remote, dest, nil
		}
	}
	remotes, err := s.runner.RunLines(ctx, repoPath, "remote")
	if err != nil {
		return "", "", err
	}
	var bestRemote, branchName string
	for _, r := range remotes {
		if r == "" {
			continue
		}
		if suffix, ok := strings.CutPrefix(rest, r+"/"); ok && suffix != "" && suffix != "HEAD" && len(r) > len(bestRemote) {
			bestRemote, branchName = r, suffix
		}
	}
	if bestRemote == "" {
		return "", "", fmt.Errorf("unknown remote for branch %q", rest)
	}
	dest := "refs/heads/" + branchName
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", dest); err != nil {
		return "", "", fmt.Errorf("invalid remote branch %q: %w", rest, err)
	}
	return bestRemote, dest, nil
}

func (s *Service) branchNotMerged(ctx context.Context, repoPath, ref string) bool {
	// Branch deletion compares against the upstream when it resolves, or HEAD.
	// Read refs and ancestry directly so the sentinel works in any Git locale.
	raw, err := s.runner.Run(ctx, repoPath, "for-each-ref", "--format=%(refname)%00%(upstream)%00%(worktreepath)%00", ref)
	actual, rest, _ := strings.Cut(raw, "\x00")
	upstream, rest, _ := strings.Cut(rest, "\x00")
	worktree, _, _ := strings.Cut(rest, "\x00")
	if err != nil || actual != ref || worktree != "" {
		return false
	}
	base := "HEAD"
	if upstream != "" {
		if hash, err := s.readCommit(ctx, repoPath, upstream); err == nil {
			base = hash
		}
	}
	_, err = s.runner.Run(ctx, repoPath, "merge-base", "--is-ancestor", ref, base)
	var gitErr *gitexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == 1
}

func (s *Service) PushBranch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "push-branch", Target: branchName}
	local, err := s.localBranchName(ctx, repoPath, branchName)
	if err != nil {
		return result, err
	}
	ref := "refs/heads/" + local
	raw, err := s.runner.Run(ctx, repoPath, "for-each-ref", "--format=%(refname)%00%(upstream:remotename)%00%(upstream:remoteref)", ref)
	if err != nil {
		return result, err
	}
	actual, rest, _ := strings.Cut(raw, "\x00")
	if actual != ref {
		return result, fmt.Errorf("local branch %q does not exist", local)
	}
	remote, destination, _ := strings.Cut(strings.TrimSuffix(rest, "\n"), "\x00")
	if remote == "" || destination == "" {
		remote, destination = "origin", ref
	}
	return s.run(ctx, repoPath, result, "push", "--porcelain", "--no-follow-tags", "-u", "--", remote, ref+":"+destination)
}

// CreateTag targets HEAD when targetCommit is empty.
func (s *Service) CreateTag(ctx context.Context, repoPath, tagName, targetCommit, message string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "create-tag", Target: tagName}
	if err := validateRef(tagName); err != nil {
		return result, err
	}
	args := []string{"tag"}
	if message != "" {
		args = append(args, "-a", "-m", message)
	} else {
		args = append(args, "--no-sign")
	}
	args = append(args, "--", tagName)
	if targetCommit != "" {
		hash, err := s.ResolveRefSHA(ctx, repoPath, targetCommit)
		if err != nil {
			return result, err
		}
		args = append(args, hash)
	}
	return s.run(ctx, repoPath, result, args...)
}

func (s *Service) DeleteTag(ctx context.Context, repoPath, tagName string, deleteRemote bool) (result model.BranchOpResult, err error) {
	result = model.BranchOpResult{Operation: "delete-tag", Target: tagName}
	ref, err := s.tagRef(ctx, repoPath, tagName)
	if err != nil {
		return result, err
	}
	defer func() { s.publishOperation(repoPath, err) }()
	result.Output, err = s.runner.Run(ctx, repoPath, "tag", "-d", "--", tagName)
	deletedLocally := err == nil
	if err != nil {
		// A retry can complete a remote deletion after the local tag was removed.
		if !deleteRemote {
			return result, fmt.Errorf("delete local tag %q: %w", tagName, err)
		}
		_, refErr := s.runner.Run(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
		var gitErr *gitexec.GitError
		if !errors.As(refErr, &gitErr) || gitErr.ExitCode != 1 || ctx.Err() != nil {
			return result, fmt.Errorf("delete local tag %q: %w", tagName, err)
		}
	}
	if deleteRemote {
		var output string
		output, err = s.runner.Run(ctx, repoPath, "push", "--porcelain", "--no-follow-tags", "--", "origin", ":"+ref)
		result.Output += output
		if err != nil {
			if deletedLocally {
				return result, fmt.Errorf("tag %q deleted locally, remote deletion failed: %w", tagName, err)
			}
			return result, fmt.Errorf("delete remote tag %q: %w", tagName, err)
		}
	}
	return result, nil
}

func (s *Service) PushTag(ctx context.Context, repoPath, tagName string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "push-tag", Target: tagName}
	ref, err := s.tagRef(ctx, repoPath, tagName)
	if err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "push", "--porcelain", "--no-follow-tags", "--", "origin", ref+":"+ref)
}

func (s *Service) PushAllTags(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "push-all-tags", Target: "origin"}
	return s.run(ctx, repoPath, result, "push", "--porcelain", "--tags", "--", "origin")
}

func (s *Service) tagRef(ctx context.Context, repoPath, name string) (string, error) {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", fmt.Errorf("invalid tag name %q", name)
	}
	ref := "refs/tags/" + name
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", ref); err != nil {
		return "", fmt.Errorf("invalid tag name %q: %w", name, err)
	}
	return ref, nil
}

func (s *Service) CherryPick(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: string(model.OpCherryPick), Target: commitHash}
	hash, err := s.ResolveRefSHA(ctx, repoPath, commitHash)
	if err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "cherry-pick", hash)
}

func (s *Service) Revert(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: string(model.OpRevert), Target: commitHash}
	hash, err := s.ResolveRefSHA(ctx, repoPath, commitHash)
	if err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "revert", "--no-edit", hash)
}

func (s *Service) Reset(ctx context.Context, repoPath, commitHash string, mode model.ResetMode) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "reset", Target: commitHash}
	switch mode {
	case model.ResetSoft, model.ResetMixed, model.ResetHard:
	default:
		return result, fmt.Errorf("invalid reset mode %q", mode)
	}
	hash, err := s.ResolveRefSHA(ctx, repoPath, commitHash)
	if err != nil {
		return result, err
	}
	return s.run(ctx, repoPath, result, "reset", "--"+string(mode), hash, "--")
}

func (s *Service) Pull(ctx context.Context, repoPath string, strategy model.PullStrategy) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "pull"}
	args := []string{"-c", "core.editor=true", "pull"}
	var staged stagedIndexSnapshot
	switch strategy {
	case model.PullFFOnly:
		args = append(args, "--ff-only")
	case model.PullRebase:
		args = append(args, "--rebase", "--autostash")
		staged = s.captureStagedIndex(ctx, repoPath)
	case model.PullMerge:
		args = append(args, "--no-rebase")
	default:
		return result, fmt.Errorf("unknown pull strategy %q", strategy)
	}
	return s.integrateWithStaged(ctx, repoPath, result, "@{u}", staged, args...)
}

func (s *Service) FastForward(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error) {
	if targetRef == "" {
		targetRef = "@{u}"
	}
	result := model.BranchOpResult{Operation: "fast-forward", Target: targetRef}
	if err := validateRef(targetRef); err != nil {
		return result, err
	}
	return s.integrate(ctx, repoPath, result, targetRef, "merge", "--ff-only", "--no-overwrite-ignore", "--", targetRef)
}

func (s *Service) Merge(ctx context.Context, repoPath, targetRef string, noFF bool) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "merge", Target: targetRef}
	if err := validateRef(targetRef); err != nil {
		return result, err
	}
	args := []string{"merge", "--no-edit", "--no-overwrite-ignore"}
	if noFF {
		return s.run(ctx, repoPath, result, append(args, "--no-ff", "--", targetRef)...)
	}
	return s.integrate(ctx, repoPath, result, targetRef, append(args, "--", targetRef)...)
}

func (s *Service) Rebase(ctx context.Context, repoPath, ontoRef string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "rebase", Target: ontoRef}
	if err := validateRef(ontoRef); err != nil {
		return result, err
	}
	staged := s.captureStagedIndex(ctx, repoPath)
	return s.integrateWithStaged(ctx, repoPath, result, ontoRef, staged, "-c", "core.editor=true", "rebase", "--", ontoRef)
}

func (s *Service) MergeBranchInto(ctx context.Context, repoPath, sourceRef, targetLocalBranch string, noFF bool) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "merge", Target: sourceRef}
	if _, err := s.ResolveRefSHA(ctx, repoPath, sourceRef); err != nil {
		return result, err
	}
	if err := s.switchClean(ctx, repoPath, targetLocalBranch); err != nil {
		return result, err
	}
	return s.Merge(ctx, repoPath, sourceRef, noFF)
}

func (s *Service) RebaseBranchOnto(ctx context.Context, repoPath, sourceLocalBranch, ontoRef string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "rebase", Target: ontoRef}
	if _, err := s.ResolveRefSHA(ctx, repoPath, ontoRef); err != nil {
		return result, err
	}
	if err := s.switchClean(ctx, repoPath, sourceLocalBranch); err != nil {
		return result, err
	}
	return s.Rebase(ctx, repoPath, ontoRef)
}

func (s *Service) FastForwardBranchTo(ctx context.Context, repoPath, targetLocalBranch, sourceRef string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "fast-forward", Target: sourceRef}
	local, err := s.localBranchName(ctx, repoPath, targetLocalBranch)
	if err != nil {
		return result, err
	}
	hash, err := s.ResolveRefSHA(ctx, repoPath, sourceRef)
	if err != nil {
		return result, err
	}
	current, err := s.currentBranch(ctx, repoPath)
	if err != nil {
		return result, err
	}
	ref := "refs/heads/" + local
	if ref == current {
		return s.FastForward(ctx, repoPath, sourceRef)
	}
	before, err := s.runner.Run(ctx, repoPath, "show-ref", "--verify", "--hash", ref)
	if err != nil {
		return result, err
	}
	result, err = s.run(ctx, repoPath, result, "fetch", "--no-tags", "--no-prune", "--no-prune-tags",
		"--no-recurse-submodules", "--no-write-fetch-head", "--no-auto-maintenance", "--refmap=", "--", ".", hash+":"+ref)
	result.FastForward = err == nil && strings.TrimSpace(before) != hash
	return result, err
}

func (s *Service) switchClean(ctx context.Context, repoPath, name string) error {
	local, err := s.localBranchName(ctx, repoPath, name)
	if err != nil {
		return err
	}
	current, err := s.currentBranch(ctx, repoPath)
	if err != nil || current == "refs/heads/"+local {
		return err
	}
	dirty, err := s.workingTreeDirty(ctx, repoPath)
	if err != nil {
		return err
	}
	if dirty {
		return ErrDirtyWorkingTree
	}
	_, err = s.runner.Run(ctx, repoPath, "switch", "--no-guess", "--no-overwrite-ignore", "--", local)
	return err
}

func (s *Service) workingTreeDirty(ctx context.Context, repoPath string) (bool, error) {
	raw, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "status", "--porcelain", "--no-renames", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	return len(raw) > 0, err
}

func (s *Service) AbortOperation(ctx context.Context, repoPath string) error {
	state, _, _, err := s.inProgressOperation(ctx, repoPath, false, true)
	if err != nil {
		return err
	}
	if !state.InProgress {
		return errors.New("no merge, rebase, cherry-pick, or revert in progress")
	}
	var staged stagedIndexSnapshot
	if state.Kind == model.OpRebase {
		staged = s.captureRebaseAutostashIndex(ctx, repoPath)
	}
	_, err = s.runWithStaged(ctx, repoPath, model.BranchOpResult{Operation: "abort", Target: string(state.Kind)}, staged,
		"-c", "core.editor=true", string(state.Kind), "--abort")
	return err
}

func (s *Service) ContinueOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "continue"}
	state, _, _, err := s.inProgressOperation(ctx, repoPath, false, true)
	if err != nil {
		return result, err
	}
	result.Target = string(state.Kind)
	switch state.Kind {
	case model.OpMerge:
		return s.run(ctx, repoPath, result, "commit", "--no-edit")
	case model.OpRebase:
		staged := s.captureRebaseAutostashIndex(ctx, repoPath)
		return s.runWithStaged(ctx, repoPath, result, staged, "-c", "core.editor=true", string(state.Kind), "--continue")
	case model.OpCherryPick, model.OpRevert:
		return s.run(ctx, repoPath, result, "-c", "core.editor=true", string(state.Kind), "--continue")
	default:
		return result, errors.New("no merge, rebase, cherry-pick, or revert in progress")
	}
}

func (s *Service) SkipOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	result := model.BranchOpResult{Operation: "skip"}
	state, _, _, err := s.inProgressOperation(ctx, repoPath, false, true)
	if err != nil {
		return result, err
	}
	result.Target = string(state.Kind)
	switch state.Kind {
	case model.OpRebase:
		staged := s.captureRebaseAutostashIndex(ctx, repoPath)
		return s.runWithStaged(ctx, repoPath, result, staged, "-c", "core.editor=true", string(state.Kind), "--skip")
	case model.OpCherryPick, model.OpRevert:
		return s.run(ctx, repoPath, result, "-c", "core.editor=true", string(state.Kind), "--skip")
	default:
		return result, errors.New("skip is only supported during rebase, cherry-pick, or revert")
	}
}

func (s *Service) ResolveConflict(ctx context.Context, repoPath, filePath string, resolution model.ConflictResolution) error {
	cleaned, err := cleanRepoFilePath(filePath)
	if err != nil {
		return err
	}
	switch resolution {
	case model.ConflictOurs, model.ConflictTheirs, model.ConflictMarkResolved:
	default:
		return fmt.Errorf("invalid conflict resolution %q", resolution)
	}
	raw, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "--literal-pathspecs", "ls-files", "--unmerged", "--full-name", "-z", "--", cleaned)
	if err != nil {
		return err
	}
	stages := parseUnmergedStages(raw, cleaned)
	if len(stages) == 0 {
		return fmt.Errorf("%q has no unresolved conflicts", cleaned)
	}
	info, statErr := os.Lstat(filepath.Join(repoPath, filepath.FromSlash(cleaned)))
	if statErr == nil && info.IsDir() {
		return fmt.Errorf("cannot resolve conflict for %q: working tree path is a directory", cleaned)
	}
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	switch resolution {
	case model.ConflictOurs:
		if stages[2] {
			if _, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "checkout", "--ours", "--", cleaned); err == nil {
				_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "add", "--", cleaned)
			}
		} else {
			_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "rm", "-f", "--ignore-unmatch", "--", cleaned)
		}
	case model.ConflictTheirs:
		if stages[3] {
			if _, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "checkout", "--theirs", "--", cleaned); err == nil {
				_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "add", "--", cleaned)
			}
		} else {
			_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "rm", "-f", "--ignore-unmatch", "--", cleaned)
		}
	case model.ConflictMarkResolved:
		if errors.Is(statErr, os.ErrNotExist) {
			_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "rm", "--cached", "-f", "--ignore-unmatch", "--", cleaned)
		} else {
			_, err = s.runner.Run(ctx, repoPath, "--literal-pathspecs", "add", "--", cleaned)
		}
	}
	s.publishOperation(repoPath, err)
	return err
}

func cleanRepoFilePath(path string) (string, error) {
	local := filepath.FromSlash(path)
	if !filepath.IsLocal(local) || strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("invalid repository-relative path %q", path)
	}
	for part := range strings.SplitSeq(filepath.ToSlash(local), "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("invalid repository-relative path %q", path)
		}
	}
	cleaned := filepath.ToSlash(filepath.Clean(local))
	if cleaned == "." {
		return "", fmt.Errorf("expected a file path in the repository")
	}
	return cleaned, nil
}

func parseUnmergedStages(raw []byte, exactPath string) map[int]bool {
	stages := make(map[int]bool, 3)
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, 0)
		var record []byte
		if end < 0 {
			record, raw = raw, nil
		} else {
			record, raw = raw[:end], raw[end+1:]
		}
		meta, pathBytes, ok := bytes.Cut(record, []byte{'\t'})
		if !ok || string(pathBytes) != exactPath {
			continue
		}
		fields := bytes.Fields(meta)
		if len(fields) < 3 {
			continue
		}
		if stage, err := strconv.Atoi(string(fields[2])); err == nil && stage >= 1 && stage <= 3 {
			stages[stage] = true
		}
	}
	return stages
}

func (s *Service) localBranchName(ctx context.Context, repoPath, ref string) (string, error) {
	name := strings.TrimPrefix(ref, "refs/heads/")
	if err := validateRef(name); err != nil {
		return "", err
	}
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", "refs/heads/"+name); err != nil {
		return "", fmt.Errorf("invalid local branch %q: %w", ref, err)
	}
	return name, nil
}

func (s *Service) currentBranch(ctx context.Context, repoPath string) (string, error) {
	out, err := s.runner.Run(ctx, repoPath, "symbolic-ref", "--quiet", "HEAD")
	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) && gitErr.ExitCode == 1 {
		return "", nil // Detached HEAD.
	}
	return strings.TrimSuffix(out, "\n"), err
}

// ResolveRefSHA returns the full commit hash for a ref or abbreviated commit hash.
func (s *Service) ResolveRefSHA(ctx context.Context, repoPath, ref string) (string, error) {
	if err := validateRef(ref); err != nil {
		return "", err
	}
	hash, err := s.readCommit(ctx, repoPath, ref)
	if err != nil {
		return "", fmt.Errorf("resolve commit %q: %w", ref, err)
	}
	return hash, nil
}

func validateRef(ref string) error {
	if strings.TrimSpace(ref) == "" || strings.HasPrefix(ref, "-") || strings.ContainsRune(ref, 0) {
		return fmt.Errorf("invalid Git ref %q", ref)
	}
	return nil
}

func (s *Service) integrate(ctx context.Context, repoPath string, result model.BranchOpResult, target string, args ...string) (model.BranchOpResult, error) {
	return s.integrateWithStaged(ctx, repoPath, result, target, stagedIndexSnapshot{}, args...)
}

func (s *Service) integrateWithStaged(ctx context.Context, repoPath string, result model.BranchOpResult, target string, staged stagedIndexSnapshot, args ...string) (model.BranchOpResult, error) {
	before, _ := s.readCommit(ctx, repoPath, "HEAD")
	result, err := s.runWithStaged(ctx, repoPath, result, staged, args...)
	if err != nil || before == "" {
		return result, err
	}
	lines, revErr := s.runner.RunLines(ctx, repoPath, "rev-parse", "--revs-only", "--end-of-options", "HEAD^{commit}", target+"^{commit}")
	if revErr == nil && len(lines) == 2 && lines[0] != before && lines[0] == lines[1] {
		_, ancestorErr := s.runner.Run(ctx, repoPath, "merge-base", "--is-ancestor", before, lines[0])
		result.FastForward = ancestorErr == nil
	}
	return result, nil
}

func (s *Service) readCommit(ctx context.Context, repoPath, ref string) (string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(raw), err
}

func (s *Service) run(ctx context.Context, repoPath string, result model.BranchOpResult, args ...string) (model.BranchOpResult, error) {
	return s.runWithStaged(ctx, repoPath, result, stagedIndexSnapshot{}, args...)
}

func (s *Service) runWithStaged(ctx context.Context, repoPath string, result model.BranchOpResult, staged stagedIndexSnapshot, args ...string) (model.BranchOpResult, error) {
	var err error
	result.Output, err = s.runner.Run(ctx, repoPath, args...)
	if err != nil {
		if state, stateErr := s.OperationState(ctx, repoPath); stateErr == nil && state.HasConflicts {
			result.HasConflicts, result.ConflictFiles = true, state.ConflictFiles
			err = fmt.Errorf("%s has unresolved conflicts in %d file(s): %w", result.Operation, len(state.ConflictFiles), err)
		} else {
			err = fmt.Errorf("%s failed: %w", result.Operation, err)
		}
	} else if result.Operation == "pull" || staged.valid() {
		// git pull --rebase --autostash (and rebase --continue/--skip/--abort with
		// an autostash) exits 0 even when reapplying the autostash conflicts.
		if state, stateErr := s.OperationState(ctx, repoPath); stateErr == nil {
			if state.HasConflicts {
				result.HasConflicts, result.ConflictFiles = true, state.ConflictFiles
				err = fmt.Errorf("%s reapplied autostash with unresolved conflicts in %d file(s); your local changes are saved in stash", result.Operation, len(state.ConflictFiles))
			} else if !state.InProgress && staged.valid() {
				// Git's autostash reapplies without --index, unstaging previously staged changes.
				s.restoreStagedIndex(ctx, repoPath, staged)
			}
		}
	}
	s.publishOperation(repoPath, err)
	return result, err
}

type stagedIndexSnapshot struct {
	baseTree  string
	indexTree string
}

func (st stagedIndexSnapshot) valid() bool {
	return st.baseTree != "" && st.indexTree != "" && st.baseTree != st.indexTree
}

type treeDiffEntry struct {
	newMode string
	newOID  string
	status  string
	path    string
}

func (s *Service) captureStagedIndex(ctx context.Context, repoPath string) stagedIndexSnapshot {
	_, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "diff", "--cached", "--quiet")
	var gitErr *gitexec.GitError
	if err == nil || !errors.As(err, &gitErr) || gitErr.ExitCode != 1 {
		return stagedIndexSnapshot{}
	}
	baseTree, err := s.readTree(ctx, repoPath, "HEAD^{tree}")
	if err != nil || baseTree == "" {
		return stagedIndexSnapshot{}
	}
	indexTree, err := s.writeIndexTree(ctx, repoPath)
	if err != nil || indexTree == "" || indexTree == baseTree {
		return stagedIndexSnapshot{}
	}
	return stagedIndexSnapshot{baseTree: baseTree, indexTree: indexTree}
}

func (s *Service) captureRebaseAutostashIndex(ctx context.Context, repoPath string) stagedIndexSnapshot {
	gitDir, err := s.resolveGitDir(ctx, repoPath)
	if err != nil || gitDir == "" {
		return stagedIndexSnapshot{}
	}
	var oid string
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if cand := readGitFirstLine(filepath.Join(gitDir, dir, "autostash")); isHexCommitSHA(cand) {
			oid = cand
			break
		}
	}
	if oid == "" {
		return stagedIndexSnapshot{}
	}
	baseTree, err := s.readTree(ctx, repoPath, oid+"^1^{tree}")
	if err != nil || baseTree == "" {
		return stagedIndexSnapshot{}
	}
	indexTree, err := s.readTree(ctx, repoPath, oid+"^2^{tree}")
	if err != nil || indexTree == "" || indexTree == baseTree {
		return stagedIndexSnapshot{}
	}
	return stagedIndexSnapshot{baseTree: baseTree, indexTree: indexTree}
}

func (s *Service) restoreStagedIndex(ctx context.Context, repoPath string, staged stagedIndexSnapshot) {
	if !staged.valid() {
		return
	}
	newHeadTree, err := s.readTree(ctx, repoPath, "HEAD^{tree}")
	if err != nil || newHeadTree == "" {
		return
	}
	curIndexTree, err := s.writeIndexTree(ctx, repoPath)
	if err != nil || curIndexTree == "" {
		return
	}
	if newHeadTree == staged.baseTree && curIndexTree == staged.indexTree {
		return
	}
	mergedTree := staged.indexTree
	if newHeadTree != staged.baseTree {
		mergedTree, err = s.mergeStagedTree(ctx, repoPath, staged.baseTree, newHeadTree, staged.indexTree)
		if err != nil || mergedTree == "" {
			if isGitUsageError(err) {
				s.restoreDisjointStagedIndex(ctx, repoPath, staged, newHeadTree)
			}
			return
		}
	}
	if curIndexTree == mergedTree {
		return
	}
	entries, err := s.diffTrees(ctx, repoPath, curIndexTree, mergedTree)
	if err != nil {
		return
	}
	s.applyTreeEntriesToIndex(ctx, repoPath, entries)
}

func (s *Service) readTree(ctx context.Context, repoPath, ref string) (string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "rev-parse", "--verify", "--quiet", "--end-of-options", ref)
	tree := strings.TrimSpace(raw)
	if err != nil || !isHexCommitSHA(tree) {
		return "", err
	}
	return tree, nil
}

func (s *Service) writeIndexTree(ctx context.Context, repoPath string) (string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "write-tree")
	tree := strings.TrimSpace(raw)
	if err != nil || !isHexCommitSHA(tree) {
		return "", err
	}
	return tree, nil
}

func (s *Service) mergeStagedTree(ctx context.Context, repoPath, baseTree, newHeadTree, indexTree string) (string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "--no-optional-locks", "merge-tree", "--write-tree", "--no-messages", "--merge-base="+baseTree, newHeadTree, indexTree)
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(raw, "\n")
	tree := strings.TrimSpace(first)
	if !isHexCommitSHA(tree) {
		return "", fmt.Errorf("unexpected merge-tree output %q", tree)
	}
	return tree, nil
}

func isGitUsageError(err error) bool {
	var gitErr *gitexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == 129
}

// shortcut: Git < 2.40 lacks merge-tree --write-tree --merge-base, so fallback only restores
// staged paths disjoint from incoming HEAD changes; remove once minimum supported Git >= 2.40.
func (s *Service) restoreDisjointStagedIndex(ctx context.Context, repoPath string, staged stagedIndexSnapshot, newHeadTree string) {
	stagedEntries, err := s.diffTrees(ctx, repoPath, staged.baseTree, staged.indexTree)
	if err != nil || len(stagedEntries) == 0 {
		return
	}
	headEntries, err := s.diffTrees(ctx, repoPath, staged.baseTree, newHeadTree)
	if err != nil {
		return
	}
	var safe []treeDiffEntry
	for _, se := range stagedEntries {
		if !slices.ContainsFunc(headEntries, func(he treeDiffEntry) bool { return pathsOverlapDF(se.path, he.path) }) {
			safe = append(safe, se)
		}
	}
	s.applyTreeEntriesToIndex(ctx, repoPath, safe)
}

func pathsOverlapDF(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (s *Service) diffTrees(ctx context.Context, repoPath, treeA, treeB string) ([]treeDiffEntry, error) {
	raw, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "diff-tree", "-r", "-z", "--no-renames", treeA, treeB)
	if err != nil {
		return nil, err
	}
	return parseDiffTreeZ(raw), nil
}

func parseDiffTreeZ(raw []byte) []treeDiffEntry {
	var entries []treeDiffEntry
	for len(raw) > 0 {
		metaEnd := bytes.IndexByte(raw, 0)
		if metaEnd < 0 {
			break
		}
		meta := string(raw[:metaEnd])
		raw = raw[metaEnd+1:]
		pathEnd := bytes.IndexByte(raw, 0)
		if pathEnd < 0 {
			break
		}
		path := string(raw[:pathEnd])
		raw = raw[pathEnd+1:]
		fields := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(fields) < 5 || path == "" {
			continue
		}
		entries = append(entries, treeDiffEntry{
			newMode: fields[1],
			newOID:  fields[3],
			status:  fields[4],
			path:    path,
		})
	}
	return entries
}

// applyTreeEntriesToIndex updates only the changed index entries so untouched
// stat-cache entries and sparse-checkout skip-worktree flags stay intact.
func (s *Service) applyTreeEntriesToIndex(ctx context.Context, repoPath string, entries []treeDiffEntry) {
	if len(entries) == 0 {
		return
	}
	var deletes, updates bytes.Buffer
	for _, e := range entries {
		if e.status == "D" {
			fmt.Fprintf(&deletes, "0 %s\t%s\x00", e.newOID, e.path)
		} else if e.newMode != "" && e.newMode != "000000" && e.newMode != "040000" {
			fmt.Fprintf(&updates, "%s %s\t%s\x00", e.newMode, e.newOID, e.path)
		}
	}
	payload := append(deletes.Bytes(), updates.Bytes()...)
	if len(payload) == 0 {
		return
	}
	if _, err := s.runner.RunWithStdin(ctx, repoPath, payload, "update-index", "-z", "--index-info"); err == nil {
		// Refresh stat cache for restored entries so --no-optional-locks status avoids re-hashing them.
		_, _ = s.runner.Run(ctx, repoPath, "update-index", "-q", "--refresh")
	}
}

func (s *Service) publishOperation(repoPath string, err error) {
	if s.bus != nil {
		s.bus.Publish(model.Event{Type: model.EventBranchOperationCompleted, At: time.Now(), RepoPath: repoPath, Err: err})
	}
}
