// Package lfs uses Git LFS to inspect and manage large-file objects.
package lfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

func NewService(runner *gitexec.Runner, bus *eventbus.Bus) *Service {
	return &Service{runner: runner, bus: bus}
}

func ParsePointer(text string) (model.LFSPointer, bool) {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 3 || strings.TrimSuffix(lines[0], "\r") != "version https://git-lfs.github.com/spec/v1" {
		return model.LFSPointer{}, false
	}
	oid, ok := strings.CutPrefix(strings.TrimSuffix(lines[1], "\r"), "oid sha256:")
	if !ok || len(oid) != 64 || strings.ContainsFunc(oid, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	}) {
		return model.LFSPointer{}, false
	}
	size, ok := strings.CutPrefix(strings.TrimSuffix(lines[2], "\r"), "size ")
	if !ok || size == "" || size[0] < '0' || size[0] > '9' {
		return model.LFSPointer{}, false
	}
	bytes, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return model.LFSPointer{}, false
	}
	return model.LFSPointer{OID: oid, SizeBytes: bytes}, true
}

// ParseDiffPointers reconstructs the old and new sides from the available hunk lines.
func ParseDiffPointers(diff model.FileDiff) (oldPtr, newPtr *model.LFSPointer, ok bool) {
	if diff.Truncated || diff.TooLarge || diff.IsBinary {
		return nil, nil, false
	}
	oldPtr = pointerSide(diff.Hunks, model.DiffDeletion)
	newPtr = pointerSide(diff.Hunks, model.DiffAddition)
	return oldPtr, newPtr, oldPtr != nil || newPtr != nil
}

func pointerSide(hunks []model.DiffHunk, change model.DiffLineKind) *model.LFSPointer {
	var lines []string
	for _, hunk := range hunks {
		start := hunk.OldStart
		if change == model.DiffAddition {
			start = hunk.NewStart
		}
		lineNumber := max(1, start)
		for _, line := range hunk.Lines {
			if line.Kind != model.DiffContext && line.Kind != change {
				continue
			}
			if lineNumber != len(lines)+1 || len(lines) == 3 {
				return nil
			}
			lines = append(lines, line.Text)
			lineNumber++
		}
	}
	if ptr, ok := ParsePointer(strings.Join(lines, "\n")); ok {
		return &ptr
	}
	return nil
}

func (s *Service) Status(ctx context.Context, repoPath string) (model.LFSStatus, error) {
	var status model.LFSStatus
	if err := ctx.Err(); err != nil || !s.runner.HasLFS() {
		return status, err
	}
	status.Installed = true
	dir, err := s.runner.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return status, err
	}
	dir = filepath.Join(strings.TrimSuffix(dir, "\n"), "lfs")
	metadata, err := os.Stat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return status, err
	}
	enabled := err == nil && metadata.IsDir()
	if !enabled {
		filter, err := s.runner.Run(ctx, repoPath, "config", "--local", "--get", "filter.lfs.process")
		if err != nil && !isMissingValue(ctx, err) {
			return status, err
		}
		enabled = strings.TrimSpace(filter) != ""
	}
	rules, err := s.hasRules(ctx, repoPath, "--untracked")
	if err != nil {
		return status, err
	}
	files := rules
	if enabled && !rules {
		files, err = hasEntries(filepath.Join(dir, "objects"))
		if err != nil {
			return status, err
		}
		if !files {
			// The index may still reference pointers after rules are removed in the worktree.
			files, err = s.hasRules(ctx, repoPath, "--cached")
			if err != nil {
				return status, err
			}
		}
	}
	var patterns, raw string
	var patternsErr, filesErr error
	var reads sync.WaitGroup
	if rules {
		reads.Go(func() {
			patterns, patternsErr = s.runner.RunLFS(ctx, repoPath, "track")
		})
	}
	if files {
		reads.Go(func() {
			raw, filesErr = s.runner.RunLFS(ctx, repoPath, "ls-files")
		})
	}
	reads.Wait()
	if patternsErr != nil {
		return status, patternsErr
	}
	for line := range strings.SplitSeq(patterns, "\n") {
		if line == "Listing excluded patterns" {
			break
		}
		line, ok := strings.CutPrefix(line, "    ")
		if i := strings.LastIndex(line, " ("); ok && i > 0 && strings.HasSuffix(line, ")") {
			status.TrackedPatterns = append(status.TrackedPatterns, line[:i])
		}
	}
	status.Enabled = enabled || len(status.TrackedPatterns) > 0
	if !status.Enabled {
		return status, nil
	}
	if filesErr != nil {
		return status, filesErr
	}
	for line := range strings.SplitSeq(raw, "\n") {
		if !summaryRecord.MatchString(line) {
			continue
		}
		status.TotalFiles++
		if line[11] == '-' {
			status.PointerCount++
		}
	}
	return status, nil
}

// shortcut: an embedded newline followed by a record-shaped prefix can skew the
// header count; use the exact JSON file list when displaying the details.
var summaryRecord = regexp.MustCompile(`^[0-9a-f]{10} [*-] `)

func isMissingValue(ctx context.Context, err error) bool {
	var gitErr *gitexec.GitError
	return ctx.Err() == nil && errors.As(err, &gitErr) && gitErr.ExitCode == 1
}

func (s *Service) hasRules(ctx context.Context, repoPath, source string) (bool, error) {
	const rule = `^[[:space:]]*([^"#[:space:]][^[:space:]]*|"([^"\\]|\\.)*")[[:space:]]+(.*[[:space:]])?filter=lfs([[:space:]]|$)`
	_, err := s.runner.Run(ctx, repoPath, "grep", "--threads=1", source, "-q", "-E", rule, "--", ":(glob)**/.gitattributes")
	if isMissingValue(ctx, err) {
		return false, nil
	}
	return err == nil, err
}

func hasEntries(path string) (bool, error) {
	dir, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) ListTrackedFiles(ctx context.Context, repoPath string) ([]model.LFSFile, error) {
	// JSON preserves exact sizes and paths. Older Git LFS versions only provide human-readable sizes.
	raw, err := s.runner.RunLFS(ctx, repoPath, "ls-files", "--json")
	if err != nil {
		var gitErr *gitexec.GitError
		if errors.As(err, &gitErr) && strings.Contains(gitErr.Stderr, "unknown flag: --json") {
			raw, err = s.runner.RunLFS(ctx, repoPath, "ls-files", "-l", "-s")
			if err == nil {
				return parseFileList(raw)
			}
		}
		return nil, err
	}
	var result struct {
		Files []struct {
			Name     string `json:"name"`
			OID      string `json:"oid"`
			Size     int64  `json:"size"`
			Checkout bool   `json:"checkout"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("parse Git LFS files: %w", err)
	}
	files := make([]model.LFSFile, 0, len(result.Files))
	for _, file := range result.Files {
		files = append(files, model.LFSFile{Path: file.Name, OID: file.OID, SizeBytes: file.Size, Downloaded: file.Checkout})
	}
	return files, nil
}

func parseFileList(raw string) ([]model.LFSFile, error) {
	var files []model.LFSFile
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		oid, rest, _ := strings.Cut(line, " ")
		marker, rest, _ := strings.Cut(rest, " ")
		i := strings.LastIndex(rest, " (")
		if oid == "" || marker != "*" && marker != "-" || i <= 0 || !strings.HasSuffix(rest, ")") {
			return nil, fmt.Errorf("invalid Git LFS file record %q", line)
		}
		size, err := parseSize(rest[i+2 : len(rest)-1])
		if err != nil {
			return nil, err
		}
		files = append(files, model.LFSFile{Path: rest[:i], OID: oid, SizeBytes: size, Downloaded: marker == "*"})
	}
	return files, nil
}

func parseSize(text string) (int64, error) {
	number, unit, _ := strings.Cut(text, " ")
	value, err := strconv.ParseFloat(number, 64)
	multiplier := map[string]float64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "PB": 1e15, "EB": 1e18}[unit]
	bytes := math.Round(value * multiplier)
	if err != nil || multiplier == 0 || math.IsNaN(bytes) || bytes < 0 || bytes >= math.Exp2(63) {
		return 0, fmt.Errorf("invalid Git LFS size %q", text)
	}
	return int64(bytes), nil
}

func (s *Service) Pull(ctx context.Context, repoPath, includePath string) (string, error) {
	if includePath == "" {
		return s.run(ctx, repoPath, "pull")
	}
	if err := validatePath(includePath); err != nil {
		return "", err
	}
	return s.run(ctx, repoPath, "pull", "-I", includePath)
}

func (s *Service) Install(ctx context.Context, repoPath string) error {
	_, err := s.run(ctx, repoPath, "install", "--local")
	return err
}

func (s *Service) Fetch(ctx context.Context, repoPath string) (string, error) {
	return s.run(ctx, repoPath, "fetch")
}

func (s *Service) Prune(ctx context.Context, repoPath string, dryRun bool) (string, error) {
	if dryRun {
		return s.runner.RunLFS(ctx, repoPath, "prune", "--dry-run")
	}
	return s.run(ctx, repoPath, "prune")
}

func (s *Service) Track(ctx context.Context, repoPath, pattern string) error {
	if !validArgument(pattern) {
		return fmt.Errorf("invalid Git LFS pattern %q", pattern)
	}
	_, err := s.run(ctx, repoPath, "track", pattern)
	return err
}

func (s *Service) Untrack(ctx context.Context, repoPath, pattern string) error {
	if !validArgument(pattern) {
		return fmt.Errorf("invalid Git LFS pattern %q", pattern)
	}
	_, err := s.run(ctx, repoPath, "untrack", pattern)
	return err
}

func (s *Service) ListLocks(ctx context.Context, repoPath string) ([]model.LFSLock, error) {
	raw, err := s.runner.RunLFS(ctx, repoPath, "locks", "--json")
	if err != nil {
		return nil, err
	}
	var locks []struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		Owner struct {
			Name string `json:"name"`
		} `json:"owner"`
	}
	if err := json.Unmarshal([]byte(raw), &locks); err != nil {
		return nil, fmt.Errorf("parse Git LFS locks: %w", err)
	}
	result := make([]model.LFSLock, 0, len(locks))
	for _, lock := range locks {
		result = append(result, model.LFSLock{ID: lock.ID, Path: lock.Path, Owner: lock.Owner.Name})
	}
	return result, nil
}

func (s *Service) Lock(ctx context.Context, repoPath, filePath string) error {
	if err := validatePath(filePath); err != nil {
		return err
	}
	_, err := s.run(ctx, repoPath, "lock", "--", filePath)
	return err
}

func (s *Service) Unlock(ctx context.Context, repoPath, filePath string, force bool) error {
	if err := validatePath(filePath); err != nil {
		return err
	}
	args := []string{"unlock"}
	if force {
		args = append(args, "--force")
	}
	_, err := s.run(ctx, repoPath, append(args, "--", filePath)...)
	return err
}

func validatePath(path string) error {
	if !validArgument(path) || !filepath.IsLocal(filepath.FromSlash(path)) || filepath.Clean(path) == "." {
		return fmt.Errorf("invalid repository-relative Git LFS path %q", path)
	}
	return nil
}

func validArgument(value string) bool {
	return strings.TrimSpace(value) != "" && !strings.HasPrefix(value, "-") && !strings.ContainsFunc(value, unicode.IsControl)
}

func (s *Service) run(ctx context.Context, repoPath string, args ...string) (string, error) {
	output, err := s.runner.RunLFS(ctx, repoPath, args...)
	if s.bus != nil {
		s.bus.Publish(model.Event{Type: model.EventLFSOperationCompleted, At: time.Now(), RepoPath: repoPath, Err: err})
	}
	return output, err
}
