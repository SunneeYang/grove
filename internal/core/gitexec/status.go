package gitexec

import (
	"fmt"
	"strconv"
	"strings"

	"grove/internal/core/model"
)

type Status struct {
	Branch         string
	HeadSHA        string
	Upstream       string
	Detached       bool
	Ahead          int
	Behind         int
	StagedCount    int
	UnstagedCount  int
	UntrackedCount int
	Changes        []model.FileChange
}

// ParseStatusPorcelainV2 parses git status --porcelain=v2 --branch, with or
// without -z. A path changed in both the index and worktree has two entries.
func ParseStatusPorcelainV2(data []byte) (Status, error) {
	var status Status
	rest := string(data)
	nul := strings.Contains(rest, "\x00")
	separator := "\n"
	if nul {
		separator = "\x00"
	}
	for rest != "" {
		var record string
		record, rest, _ = strings.Cut(rest, separator)
		var err error
		switch {
		case strings.HasPrefix(record, "# "):
			err = status.parseHeader(record[2:])
		case strings.HasPrefix(record, "? "):
			var path string
			path, err = statusPath(record[2:], nul)
			if err == nil {
				status.UntrackedCount++
				status.Changes = append(status.Changes, model.FileChange{Path: path, Status: "?"})
			}
		case strings.HasPrefix(record, "! "):
			continue
		case strings.HasPrefix(record, "1 "):
			err = status.parseTracked(record, 9, "", nul)
		case strings.HasPrefix(record, "2 "):
			var original string
			var found bool
			if nul {
				original, rest, found = strings.Cut(rest, separator)
			} else {
				record, original, found = strings.Cut(record, "\t")
			}
			if !found {
				return Status{}, fmt.Errorf("invalid porcelain v2 rename: missing original path in %q", record)
			}
			if original, err = statusPath(original, nul); err == nil {
				err = status.parseTracked(record, 10, original, nul)
			}
		case strings.HasPrefix(record, "u "):
			err = status.parseTracked(record, 11, "", nul)
		default:
			err = fmt.Errorf("unknown status record")
		}
		if err != nil {
			return Status{}, fmt.Errorf("invalid porcelain v2 record %q: %w", record, err)
		}
	}
	return status, nil
}

func (s *Status) parseHeader(header string) error {
	key, value, _ := strings.Cut(header, " ")
	switch key {
	case "branch.oid":
		if value != "(initial)" {
			s.HeadSHA = value
		}
	case "branch.head":
		s.Detached = value == "(detached)"
		if !s.Detached {
			s.Branch = value
		}
	case "branch.upstream":
		s.Upstream = value
	case "branch.ab":
		if value == "+? -?" {
			return nil
		}
		ahead, behind, _ := strings.Cut(value, " ")
		if !strings.HasPrefix(ahead, "+") || !strings.HasPrefix(behind, "-") {
			return fmt.Errorf("invalid ahead/behind counts %q", value)
		}
		a, aheadErr := strconv.Atoi(ahead[1:])
		b, behindErr := strconv.Atoi(behind[1:])
		if aheadErr != nil || behindErr != nil || a < 0 || b < 0 {
			return fmt.Errorf("invalid ahead/behind counts %q", value)
		}
		s.Ahead, s.Behind = a, b
	}
	return nil
}

func (s *Status) parseTracked(record string, fieldCount int, original string, nul bool) error {
	fields := strings.SplitN(record, " ", fieldCount)
	if len(fields) != fieldCount || len(fields[1]) != 2 {
		return fmt.Errorf("invalid tracked entry")
	}
	path, err := statusPath(fields[fieldCount-1], nul)
	if err != nil {
		return err
	}
	if fields[0] == "u" {
		switch fields[1] {
		case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
		default:
			return fmt.Errorf("invalid unmerged status %q", fields[1])
		}
		s.UnstagedCount++
		s.Changes = append(s.Changes, model.FileChange{Path: path, Status: "U", ConflictCode: fields[1]})
		return nil
	}
	for i, code := range []byte(fields[1]) {
		switch code {
		case '.':
			continue
		case 'M', 'T', 'A', 'D', 'R', 'C':
		default:
			return fmt.Errorf("invalid tracked status %q", code)
		}
		change := model.FileChange{Path: path, Status: string(code), Staged: i == 0}
		if code == 'R' || code == 'C' {
			change.OldPath = original
		}
		if change.Staged {
			s.StagedCount++
		} else {
			s.UnstagedCount++
		}
		s.Changes = append(s.Changes, change)
	}
	return nil
}

func statusPath(path string, nul bool) (string, error) {
	if path == "" {
		return "", fmt.Errorf("empty path")
	}
	if !nul && strings.HasPrefix(path, "\"") {
		return strconv.Unquote(path)
	}
	return path, nil
}
