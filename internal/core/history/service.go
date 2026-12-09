package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

type Service struct {
	runner *gitexec.Runner
	diffs  *diff.Service
}

func NewService(runner *gitexec.Runner, cfg *config.Config, hl *highlight.Highlighter) *Service {
	return &Service{runner: runner, diffs: diff.NewService(runner, cfg, hl)}
}

type CommitQuery struct {
	Skip        int
	Limit       int
	Search      string
	Author      string
	FilePath    string
	AllBranches bool
	Ref         string                // Full branch ref, when the history is filtered to a branch.
	SortOrder   model.CommitSortOrder // Defaults to SortByDate.
}

const commitFormat = "--format=%H%x00%h%x00%an%x00%ae%x00%aI%x00%s%x00%D%x00%P%x00%b"

var commitDecorationArgs = []string{
	"--decorate=short", "--decorate-refs=refs/heads", "--decorate-refs=refs/remotes",
	"--decorate-refs=refs/tags", "--decorate-refs=HEAD",
}

func (s *Service) ListCommits(ctx context.Context, repoPath string, query CommitQuery) ([]model.CommitItem, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 200
	}
	order := "--date-order"
	if query.SortOrder == model.SortByTopo {
		order = "--topo-order"
	}
	logArgs := append([]string{
		"--literal-pathspecs", "log", "--no-color", "--no-show-signature", "--no-notes",
		"-z", commitFormat, "--fixed-strings", "--regexp-ignore-case",
	}, commitDecorationArgs...)
	if query.Author != "" {
		logArgs = append(logArgs, "--author="+query.Author)
	}
	paths := []string{"--"}
	if query.FilePath != "" {
		if !filepath.IsLocal(filepath.FromSlash(query.FilePath)) || strings.ContainsRune(query.FilePath, 0) {
			return nil, fmt.Errorf("invalid repository-relative path %q", query.FilePath)
		}
		paths = append(paths, query.FilePath)
	}
	args := slices.Concat(logArgs, []string{order})
	var headIndex int
	if query.Ref != "" {
		if !(strings.HasPrefix(query.Ref, "refs/heads/") || strings.HasPrefix(query.Ref, "refs/remotes/")) {
			return nil, fmt.Errorf("invalid history branch ref %q", query.Ref)
		}
		ref, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--end-of-options", query.Ref+"^{commit}")
		if err != nil {
			return nil, err
		}
		args = append(args, strings.TrimSpace(ref))
	} else if query.AllBranches {
		args = append(args, "--branches", "--remotes", "--tags")
		headIndex = len(args)
		args = append(args, "HEAD")
	}
	search := query.Search
	var matches []model.CommitItem
	if hex := strings.TrimSpace(search); isSHAQuery(hex) {
		search = hex
		var err error
		matches, err = s.findCommitsBySHA(ctx, repoPath, strings.ToLower(hex), logArgs, paths)
		if err != nil {
			return nil, err
		}
	}
	if search != "" {
		args = append(args, "--grep="+search)
	}
	skip := max(0, query.Skip)
	if skip <= len(matches) && len(matches)-skip >= limit {
		items := matches[skip : skip+limit]
		BuildGraph(items, "")
		return items, nil
	}
	if len(matches) == 0 {
		args = append(args, "--skip="+strconv.Itoa(skip), "--max-count="+strconv.Itoa(limit))
	} else {
		// Page the merged results after removing duplicates from the message matches.
		args = append(args, "--max-count="+strconv.Itoa(limit+min(skip, math.MaxInt-limit)))
	}
	args = append(args, paths...)
	raw, err := s.runner.RunBytes(ctx, repoPath, args...)
	if err != nil && query.Ref == "" {
		_, headErr := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "HEAD")
		var gitErr *gitexec.GitError
		if errors.As(headErr, &gitErr) && gitErr.ExitCode == 1 {
			if query.AllBranches {
				raw, err = s.runner.RunBytes(ctx, repoPath, slices.Delete(args, headIndex, headIndex+1)...)
			} else {
				raw, err = nil, nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	items, err := parseCommits(raw, false)
	if err != nil {
		return nil, err
	}
	if len(matches) > 0 {
		seen := make(map[string]bool, len(matches))
		for _, item := range matches {
			seen[item.Hash] = true
		}
		for _, item := range items {
			if !seen[item.Hash] {
				matches = append(matches, item)
			}
		}
		start := min(skip, len(matches))
		items = matches[start : start+min(limit, len(matches)-start)]
	}
	BuildGraph(items, "")
	return items, nil
}

func isSHAQuery(query string) bool {
	return len(query) >= 4 && len(query) <= 40 && strings.Trim(query, "0123456789abcdefABCDEF") == ""
}

func (s *Service) findCommitsBySHA(ctx context.Context, repoPath, hex string, logArgs, paths []string) ([]model.CommitItem, error) {
	var commits []string
	if len(hex) == 40 {
		oid, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "--end-of-options", hex+"^{commit}")
		if err != nil {
			var gitErr *gitexec.GitError
			if errors.As(err, &gitErr) && gitErr.ExitCode == 1 && ctx.Err() == nil {
				return nil, nil
			}
			return nil, err
		}
		// Match only actual commit OIDs; annotated tag OIDs peel to a different commit hash.
		if oid = strings.TrimSpace(oid); oid == hex {
			commits = []string{oid}
		}
	} else {
		oids, err := s.runner.Run(ctx, repoPath, "rev-parse", "--disambiguate="+hex)
		if err != nil || oids == "" {
			return nil, err
		}
		types, err := s.runner.RunWithStdin(ctx, repoPath, []byte(oids), "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(types, "\n") {
			if oid, ok := strings.CutSuffix(line, " commit"); ok {
				commits = append(commits, oid)
			}
		}
	}
	if len(commits) == 0 {
		return nil, nil
	}
	raw, err := s.runner.RunBytes(ctx, repoPath, slices.Concat(logArgs, []string{"--no-walk=sorted"}, commits, paths)...)
	if err != nil {
		return nil, err
	}
	return parseCommits(raw, true)
}

// GetCommitDetail reads the full message body for a single commit.
func (s *Service) GetCommitDetail(ctx context.Context, repoPath, commitHash string) (model.CommitItem, error) {
	hash, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--end-of-options", commitHash+"^{commit}")
	if err != nil {
		return model.CommitItem{}, err
	}
	args := append([]string{"show", "--no-patch", "--no-color", "--no-show-signature", "--no-notes", "-z", commitFormat}, commitDecorationArgs...)
	raw, err := s.runner.RunBytes(ctx, repoPath, append(args, strings.TrimSpace(hash), "--")...)
	if err != nil {
		return model.CommitItem{}, err
	}
	items, err := parseCommits(raw, true)
	if err != nil {
		return model.CommitItem{}, err
	}
	if len(items) != 1 {
		return model.CommitItem{}, fmt.Errorf("expected one commit for %q, got %d", commitHash, len(items))
	}
	return items[0], nil
}

func parseCommits(raw []byte, includeBody bool) ([]model.CommitItem, error) {
	if len(raw) == 0 {
		return []model.CommitItem{}, nil
	}
	type record struct {
		fields  [9][]byte
		refs    [][]byte
		parents [][]byte
		date    time.Time
		hasBody bool
	}
	var records []record
	totalBytes := 0
	for len(raw) > 0 {
		var r record
		for i := range r.fields {
			idx := bytes.IndexByte(raw, 0)
			if idx < 0 {
				return nil, fmt.Errorf("incomplete Git log record")
			}
			r.fields[i] = raw[:idx]
			raw = raw[idx+1:]
		}
		date, err := time.Parse(time.RFC3339, string(r.fields[4]))
		if err != nil {
			return nil, fmt.Errorf("parse date for commit %s: %w", r.fields[0], err)
		}
		r.date = date
		r.hasBody = len(bytes.TrimSpace(r.fields[8])) > 0
		r.parents = bytes.Fields(r.fields[7])
		if len(r.fields[6]) > 0 {
			r.refs = bytes.Split(r.fields[6], []byte(", "))
		}
		totalBytes += len(r.fields[0]) + len(r.fields[1]) + len(r.fields[2]) + len(r.fields[3]) + len(r.fields[5])
		for _, ref := range r.refs {
			totalBytes += len(ref)
		}
		for _, parent := range r.parents {
			totalBytes += len(parent)
		}
		if includeBody {
			totalBytes += len(r.fields[8])
		}
		records = append(records, r)
	}

	// Copy only retained fields into a compact slab so raw %b buffers are GC'd immediately.
	var slab strings.Builder
	slab.Grow(totalBytes)
	for _, r := range records {
		slab.Write(r.fields[0])
		slab.Write(r.fields[1])
		slab.Write(r.fields[2])
		slab.Write(r.fields[3])
		slab.Write(r.fields[5])
		for _, ref := range r.refs {
			slab.Write(ref)
		}
		for _, parent := range r.parents {
			slab.Write(parent)
		}
		if includeBody {
			slab.Write(r.fields[8])
		}
	}
	buf := slab.String()
	pos := 0
	take := func(b []byte) string {
		s := buf[pos : pos+len(b)]
		pos += len(b)
		return s
	}

	items := make([]model.CommitItem, len(records))
	for i, r := range records {
		item := model.CommitItem{
			Hash:      take(r.fields[0]),
			ShortHash: take(r.fields[1]),
			Author:    take(r.fields[2]),
			Email:     take(r.fields[3]),
			Date:      r.date,
			Subject:   take(r.fields[5]),
			HasBody:   r.hasBody,
		}
		if len(r.refs) > 0 {
			item.Refs = make([]string, len(r.refs))
			for j, ref := range r.refs {
				item.Refs[j] = take(ref)
			}
		}
		item.Parents = make([]string, len(r.parents))
		for j, parent := range r.parents {
			item.Parents[j] = take(parent)
		}
		if includeBody {
			item.Body = take(r.fields[8])
		}
		items[i] = item
	}
	return items, nil
}

func (s *Service) GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error) {
	return s.diffs.GetCommitFiles(ctx, repoPath, commitHash)
}

func (s *Service) GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return s.diffs.GetCommitFileDiff(ctx, repoPath, commitHash, filePath, opts)
}
