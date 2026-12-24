package diff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/sync/errgroup"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func cleanPaths(paths []string) ([]string, error) {
	clean := make([]string, 0, len(paths))
	for _, path := range paths {
		path, err := cleanPath(path)
		if err != nil {
			return nil, err
		}
		clean = append(clean, path)
	}
	return clean, nil
}

func exitCode(err error, code int) bool {
	var gitErr *gitexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == code
}

func (s *Service) StageFiles(ctx context.Context, repoPath string, paths []string) error {
	paths, err := cleanPaths(paths)
	if err != nil || len(paths) == 0 {
		return err
	}
	_, err = s.runner.Run(ctx, repoPath, append([]string{"--literal-pathspecs", "add", "--"}, paths...)...)
	return err
}

func (s *Service) UnstageFiles(ctx context.Context, repoPath string, paths []string) error {
	paths, err := cleanPaths(paths)
	if err != nil || len(paths) == 0 {
		return err
	}
	_, err = s.runner.Run(ctx, repoPath, append([]string{"--literal-pathspecs", "restore", "--staged", "--"}, paths...)...)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if _, headErr := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "HEAD"); !exitCode(headErr, 1) {
		return err
	}
	_, err = s.runner.Run(ctx, repoPath, append([]string{"--literal-pathspecs", "rm", "--cached", "--"}, paths...)...)
	return err
}

func (s *Service) buildHunkPatch(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk, unstage, useIndexContext bool) (string, error) {
	path, err := cleanPath(filePath)
	if err != nil {
		return "", err
	}
	oldPath, newPath := quoteGitPath("a/"+path), quoteGitPath("b/"+path)
	var patch strings.Builder
	fmt.Fprintf(&patch, "diff --git %s %s\n", oldPath, newPath)

	switch {
	case hunk.OldStart == 0 && hunk.OldCount == 0:
		mode, err := s.hunkFileMode(ctx, repoPath, path, unstage, true)
		if err != nil {
			return "", err
		}
		if mode != "" {
			fmt.Fprintf(&patch, "new file mode %s\n", mode)
			oldPath = "/dev/null"
		}
	case hunk.NewStart == 0 && hunk.NewCount == 0:
		mode, err := s.hunkFileMode(ctx, repoPath, path, unstage, false)
		if err != nil {
			return "", err
		}
		if mode != "" {
			fmt.Fprintf(&patch, "deleted file mode %s\n", mode)
			newPath = "/dev/null"
		}
	}
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n@@ -%d,%d +%d,%d @@\n", oldPath, newPath, hunk.OldStart, hunk.OldCount, hunk.NewStart, hunk.NewCount)
	oldCount, newCount := 0, 0
	previousWasContent := false
	for _, line := range hunk.Lines {
		text := line.Text
		if hunk.IgnoreWhitespace && useIndexContext && line.Kind == model.DiffContext && line.IndexContext != nil {
			text = *line.IndexContext
		}
		if strings.ContainsAny(text, "\n\x00") {
			return "", fmt.Errorf("invalid characters in hunk line")
		}
		switch line.Kind {
		case model.DiffContext:
			patch.WriteByte(' ')
			oldCount++
			newCount++
		case model.DiffAddition:
			patch.WriteByte('+')
			newCount++
		case model.DiffDeletion:
			patch.WriteByte('-')
			oldCount++
		case model.DiffMeta:
			if !previousWasContent || line.Text != noNewline {
				return "", fmt.Errorf("invalid hunk metadata")
			}
		default:
			return "", fmt.Errorf("invalid hunk line kind %q", line.Kind)
		}
		previousWasContent = line.Kind != model.DiffMeta
		patch.WriteString(text)
		patch.WriteByte('\n')
	}
	if hunk.OldStart < 0 || hunk.NewStart < 0 || oldCount != hunk.OldCount ||
		newCount != hunk.NewCount || oldCount+newCount == 0 {
		return "", fmt.Errorf("invalid hunk ranges or line counts")
	}
	return patch.String(), nil
}

func (s *Service) StageHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk, unstage bool) error {
	patch, err := s.buildHunkPatch(ctx, repoPath, filePath, hunk, unstage, !unstage)
	if err != nil {
		return err
	}
	args := []string{"-c", "apply.ignoreWhitespace=no", "apply", "--cached", "--unidiff-zero", "--whitespace=nowarn"}
	if hunk.IgnoreWhitespace {
		args = append(args, "--ignore-space-change")
	}
	if unstage {
		args = append(args, "--reverse")
	}
	_, err = s.runner.RunWithStdin(ctx, repoPath, []byte(patch), append(args, "-")...)
	return err
}

func (s *Service) DiscardHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk) error {
	patch, err := s.buildHunkPatch(ctx, repoPath, filePath, hunk, false, false)
	if err != nil {
		return err
	}
	args := []string{"-c", "apply.ignoreWhitespace=no", "apply", "--reverse", "--unidiff-zero", "--whitespace=nowarn"}
	if hunk.IgnoreWhitespace {
		args = append(args, "--ignore-space-change")
	}
	_, err = s.runner.RunWithStdin(ctx, repoPath, []byte(patch), append(args, "-")...)
	return err
}

// A zero range also occurs when editing the start of an existing file.
// Only an actual file addition or deletion gets a /dev/null endpoint.
func (s *Service) hunkFileMode(ctx context.Context, repoPath, path string, unstage, addition bool) (string, error) {
	if unstage {
		status, err := s.statusWithOptions(ctx, repoPath, false, "--untracked-files=no", "--", path)
		if err != nil {
			return "", err
		}
		code := "D"
		if addition {
			code = "A"
		}
		for _, change := range status.Changes {
			if change.Path != path || !change.Staged || change.Status != code {
				continue
			}
			if addition {
				return s.indexMode(ctx, repoPath, path)
			}
			out, err := s.runner.Run(ctx, repoPath, "--literal-pathspecs", "ls-tree", "-z", "HEAD", "--", path)
			mode, _, _ := strings.Cut(out, " ")
			return mode, err
		}
		return "", nil
	}
	mode, err := s.indexMode(ctx, repoPath, path)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(path))
	if !addition && errors.Is(err, fs.ErrNotExist) {
		return mode, nil
	}
	if err != nil {
		return "", err
	}
	if addition && mode == "" {
		return worktreeMode(info), nil
	}
	return "", nil
}

func (s *Service) indexMode(ctx context.Context, repoPath, path string) (string, error) {
	out, err := s.runner.Run(ctx, repoPath, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", path)
	if err != nil {
		return "", err
	}
	for record := range strings.SplitSeq(out, "\x00") {
		modeAndHash, file, _ := strings.Cut(record, "\t")
		if file == path {
			mode, _, _ := strings.Cut(modeAndHash, " ")
			return mode, nil
		}
	}
	return "", nil
}

func (s *Service) DiscardFiles(ctx context.Context, repoPath string, paths []string) error {
	paths, err := cleanPaths(paths)
	if err != nil || len(paths) == 0 {
		return err
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, path := range paths {
		info, err := root.Lstat(filepath.FromSlash(path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return err
		case info.IsDir():
			return fmt.Errorf("discard expects file paths, got directory %q", path)
		}
	}
	args := append([]string{"--literal-pathspecs", "ls-files", "-z", "--"}, paths...)
	out, err := s.runner.Run(ctx, repoPath, args...)
	if err != nil {
		return err
	}
	tracked := make(map[string]struct{})
	for path := range strings.SplitSeq(out, "\x00") {
		tracked[path] = struct{}{}
	}
	var restore, clean []string
	for _, path := range paths {
		if _, exists := tracked[path]; exists {
			restore = append(restore, path)
		} else {
			clean = append(clean, path)
		}
	}
	if len(restore) > 0 {
		args := append([]string{"--literal-pathspecs", "restore", "--worktree", "--"}, restore...)
		if _, err := s.runner.Run(ctx, repoPath, args...); err != nil {
			return err
		}
	}
	if len(clean) > 0 {
		args := append([]string{"--literal-pathspecs", "clean", "-fd", "--"}, clean...)
		if _, err := s.runner.Run(ctx, repoPath, args...); err != nil {
			return err
		}
		pruneEmptyParents(root, clean)
	}
	return nil
}

type CommitOptions struct {
	Message string
	Amend   bool
}

type CommitMessageGenerator interface {
	Generate(ctx context.Context, repoPath string) (string, error)
}

func (s *Service) Commit(ctx context.Context, repoPath string, opts CommitOptions) (string, error) {
	args := []string{"commit"}
	if opts.Amend {
		args = append(args, "--amend")
	}
	if strings.TrimSpace(opts.Message) == "" {
		if !opts.Amend {
			return "", fmt.Errorf("commit message is required")
		}
		args = append(args, "--no-edit")
	} else {
		args = append(args, "-m", opts.Message)
	}
	if _, err := s.runner.Run(ctx, repoPath, args...); err != nil {
		return "", err
	}
	hash, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(hash), err
}

type PushOptions struct {
	Remote         string
	Branch         string
	RemoteBranch   string `json:"RemoteBranch,omitempty"`
	SetUpstream    bool
	ForceWithLease bool
	PushAllTags    bool   `json:"PushAllTags,omitempty"`
}

func (s *Service) Push(ctx context.Context, repoPath string, opts PushOptions) (string, error) {
	branch, err := s.branchName(ctx, repoPath, opts.Branch)
	if err != nil {
		return "", err
	}
	srcRef := "refs/heads/" + branch
	out, err := s.runner.Run(ctx, repoPath, "for-each-ref", "--format=%(upstream)%00%(upstream:remotename)%00%(upstream:remoteref)", srcRef)
	if err != nil {
		return "", err
	}
	upstreamFull, rest, _ := strings.Cut(strings.TrimRight(out, "\r\n"), "\x00")
	upstreamRemote, upstreamRemoteRef, _ := strings.Cut(rest, "\x00")

	remote := strings.TrimSpace(opts.Remote)
	if remote != "" {
		if strings.HasPrefix(remote, "-") || strings.ContainsFunc(remote, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			return "", fmt.Errorf("invalid remote %q", opts.Remote)
		}
	} else if upstreamRemote != "" {
		remote = upstreamRemote
	} else {
		remote = "origin"
	}

	dstRef := srcRef
	remoteBranch := strings.TrimPrefix(opts.RemoteBranch, "refs/heads/")
	if remoteBranch != "" {
		validDst, err := s.branchName(ctx, repoPath, remoteBranch)
		if err != nil {
			return "", fmt.Errorf("invalid remote branch %q: %w", opts.RemoteBranch, err)
		}
		dstRef = "refs/heads/" + validDst
	} else if upstreamRemoteRef != "" && (opts.Remote == "" || remote == upstreamRemote) {
		dstRef = upstreamRemoteRef
	}

	upstream := opts.SetUpstream
	if !upstream && upstreamFull == "" && (remoteBranch == "" || remoteBranch == branch) {
		upstream = true
	}
	args := []string{"push", "--porcelain"}
	if upstream {
		args = append(args, "-u")
	}
	if opts.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	if opts.PushAllTags {
		args = append(args, "--tags")
	}
	return s.runner.Run(ctx, repoPath, append(args, "--", remote, srcRef+":"+dstRef)...)
}

func (s *Service) branchName(ctx context.Context, repoPath, branch string) (string, error) {
	if branch == "" {
		out, err := s.runner.Run(ctx, repoPath, "symbolic-ref", "--quiet", "HEAD")
		if err != nil {
			return "", fmt.Errorf("resolve current branch: %w", err)
		}
		ref := strings.TrimSpace(out)
		if !strings.HasPrefix(ref, "refs/heads/") || len(ref) == len("refs/heads/") {
			return "", fmt.Errorf("HEAD is not on a local branch: %q", ref)
		}
		return strings.TrimPrefix(ref, "refs/heads/"), nil
	}
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", "refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("invalid branch %q: %w", branch, err)
	}
	return branch, nil
}

func (s *Service) BuildMRURL(ctx context.Context, repoPath, baseBranch string) (string, error) {
	var branch, remote string
	resolvedBase := baseBranch
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		branch, err = s.branchName(gctx, repoPath, "")
		return err
	})
	if resolvedBase == "" {
		g.Go(func() error {
			var err error
			resolvedBase, err = s.defaultBase(gctx, repoPath)
			return err
		})
	}
	g.Go(func() error {
		var err error
		remote, err = s.runner.Run(gctx, repoPath, "remote", "get-url", "origin")
		return err
	})
	if err := g.Wait(); err != nil {
		return "", err
	}
	resolvedBase = strings.TrimPrefix(resolvedBase, "refs/heads/")
	resolvedBase = strings.TrimPrefix(resolvedBase, "refs/remotes/origin/")
	return BuildMRURLFromRemote(strings.TrimSpace(remote), branch, resolvedBase)
}

func BuildMRURLFromRemote(remoteURL, sourceBranch, targetBranch string) (string, error) {
	if strings.TrimSpace(sourceBranch) == "" || strings.TrimSpace(targetBranch) == "" {
		return "", fmt.Errorf("source and target branches are required")
	}
	if !strings.Contains(remoteURL, "://") {
		host, path, ok := strings.Cut(remoteURL, ":")
		if !ok || !strings.Contains(host, "@") || strings.HasPrefix(path, "/") {
			return "", fmt.Errorf("unsupported Git remote URL")
		}
		remoteURL = "ssh://" + host + "/" + path
	}
	remote, err := url.Parse(remoteURL)
	if err != nil || remote.Hostname() == "" || remote.RawQuery != "" || remote.Fragment != "" ||
		(remote.Scheme != "ssh" && remote.Scheme != "https") {
		return "", fmt.Errorf("unsupported Git remote URL")
	}
	repo := strings.TrimSuffix(strings.Trim(remote.Path, "/"), ".git")
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || slices.Contains(parts, "") || slices.Contains(parts, ".") || slices.Contains(parts, "..") {
		return "", fmt.Errorf("Git remote requires a namespace and repository")
	}
	host := remote.Host
	if remote.Scheme == "ssh" {
		host = remote.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	web := url.URL{Scheme: "https", Host: host, Path: "/" + repo}
	if strings.EqualFold(remote.Hostname(), "github.com") {
		return web.String() + "/compare/" + url.PathEscape(targetBranch) + "..." + url.PathEscape(sourceBranch) + "?expand=1", nil
	}
	web.Path += "/-/merge_requests/new"
	web.RawQuery = url.Values{"merge_request[source_branch]": {sourceBranch}, "merge_request[target_branch]": {targetBranch}}.Encode()
	return web.String(), nil
}
