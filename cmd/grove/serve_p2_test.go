package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestP2_10_HistorySearchCommitsPagination(t *testing.T) {
	ctx := t.Context()
	repo := filepath.Join(t.TempDir(), "search-paginated")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runner := gitexec.NewRunner(1)
	if _, err := runner.Run(ctx, repo, "init", "-b", "main"); err != nil {
		t.Fatalf("git init: %v", err)
	}

	// Build 201 matching commits + 10 interleaved non-matching commits via fast-import.
	var stream bytes.Buffer
	baseTime := int64(1700000000)
	mark := 1
	writeCommit := func(msg string) {
		ts := baseTime + int64(mark)*10
		fmt.Fprintf(&stream, "commit refs/heads/main\n")
		fmt.Fprintf(&stream, "mark :%d\n", mark)
		fmt.Fprintf(&stream, "committer Alice <alice@example.com> %d +0000\n", ts)
		fmt.Fprintf(&stream, "data %d\n%s\n", len(msg), msg)
		if mark > 1 {
			fmt.Fprintf(&stream, "from :%d\n", mark-1)
		}
		content := fmt.Sprintf("entry %d\n", mark)
		fmt.Fprintf(&stream, "M 100644 inline log.txt\n")
		fmt.Fprintf(&stream, "data %d\n%s\n", len(content), content)
		mark++
	}

	const totalMatching = 201
	expectedSubjects := make(map[string]bool, totalMatching)
	for i := 1; i <= totalMatching; i++ {
		if i%20 == 0 {
			writeCommit(fmt.Sprintf("unrelated noise #%03d", i))
		}
		subj := fmt.Sprintf("p2-needle #%03d", i)
		expectedSubjects[subj] = false
		writeCommit(subj)
	}

	if _, err := runner.RunWithStdin(ctx, repo, stream.Bytes(), "fast-import", "--quiet"); err != nil {
		t.Fatalf("git fast-import: %v", err)
	}
	if _, err := runner.Run(ctx, repo, "reset", "--hard", "HEAD"); err != nil {
		t.Fatalf("git reset --hard: %v", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	client := startTestServe(t, cfgPath, nil)

	type searchResult struct {
		Commits []model.CommitItem `json:"commits"`
		HasMore bool               `json:"hasMore"`
	}

	var page1 searchResult
	client.call("history.searchCommits", map[string]any{
		"repoPath": repo,
		"query":    "p2-needle",
		"limit":    200,
		"skip":     0,
	}, &page1)
	if len(page1.Commits) != 200 || !page1.HasMore {
		t.Fatalf("page 1: expected 200 commits and hasMore=true, got len=%d hasMore=%v", len(page1.Commits), page1.HasMore)
	}

	var page2 searchResult
	client.call("history.searchCommits", map[string]any{
		"repoPath": repo,
		"query":    "p2-needle",
		"limit":    200,
		"skip":     200,
	}, &page2)
	if len(page2.Commits) != 1 || page2.HasMore {
		t.Fatalf("page 2: expected 1 commit and hasMore=false, got len=%d hasMore=%v", len(page2.Commits), page2.HasMore)
	}

	// Verify offset alias behaves identically to skip.
	var page2Offset searchResult
	client.call("history.searchCommits", map[string]any{
		"repoPath": repo,
		"query":    "p2-needle",
		"limit":    200,
		"offset":   200,
	}, &page2Offset)
	if len(page2Offset.Commits) != 1 || page2Offset.HasMore || page2Offset.Commits[0].Hash != page2.Commits[0].Hash {
		t.Fatalf("offset alias mismatch: got len=%d hasMore=%v", len(page2Offset.Commits), page2Offset.HasMore)
	}

	seenHashes := make(map[string]bool, totalMatching)
	all := append(append([]model.CommitItem(nil), page1.Commits...), page2.Commits...)
	for _, c := range all {
		if !strings.Contains(c.Subject, "p2-needle") {
			t.Fatalf("non-matching commit returned: %q", c.Subject)
		}
		if seenHashes[c.Hash] {
			t.Fatalf("duplicate commit returned across pages: %s (%q)", c.Hash, c.Subject)
		}
		seenHashes[c.Hash] = true
		if _, ok := expectedSubjects[c.Subject]; !ok {
			t.Fatalf("unexpected commit subject: %q", c.Subject)
		}
		expectedSubjects[c.Subject] = true
	}

	if len(seenHashes) != totalMatching {
		t.Fatalf("expected %d unique commits, got %d", totalMatching, len(seenHashes))
	}
	for subj, found := range expectedSubjects {
		if !found {
			t.Fatalf("omitted matching commit: %q", subj)
		}
	}
}
