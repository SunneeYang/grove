package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"grove/internal/core/gitexec"
)

func TestTUIFilteredHistoryPaginationUsesFilteredGraph(t *testing.T) {
	w, m := appFixture(t, "")
	repo := w.dirty

	// Create 30 commits on repo where every 3rd commit matches "needle" (separated by unmatched parents).
	r := gitexec.NewRunner(2)
	defer r.Close()
	for i := 1; i <= 30; i++ {
		name := fmt.Sprintf("f%02d.txt", i)
		if err := os.WriteFile(filepath.Join(repo, name), []byte(fmt.Sprintf("v%d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(t.Context(), repo, "add", name); err != nil {
			t.Fatal(err)
		}
		msg := fmt.Sprintf("chore: step %02d", i)
		if i%3 == 0 {
			msg = fmt.Sprintf("needle: match %02d", i)
		}
		if _, err := r.Run(t.Context(), repo, "commit", "-m", msg); err != nil {
			t.Fatal(err)
		}
	}

	m.queries[2] = "needle"
	drain(t, m, m.loadGraph(false))

	if len(m.stage.commits) != 10 {
		t.Fatalf("expected 10 filtered commits, got %d", len(m.stage.commits))
	}
	if m.stage.lanes > 2 {
		t.Fatalf("filtered TUI graph exploded to %d lanes, want <= 2", m.stage.lanes)
	}
	for i, c := range m.stage.commits {
		if c.Graph == nil {
			t.Fatalf("commit %d missing graph row", i)
		}
		if len(c.Parents) == 0 {
			t.Fatalf("commit %d lost real parent hashes", i)
		}
		if !c.Graph.Disconnected {
			t.Fatalf("commit %d (%s) expected Disconnected=true for missing parent", i, c.ShortHash)
		}
		if len(c.Graph.Passing) != 0 {
			t.Fatalf("commit %d expected 0 passing edges, got %d", i, len(c.Graph.Passing))
		}
	}

	// Simulate pagination rebuild via loadGraph(true) appending remaining filtered matches.
	m.stage.commits = m.stage.commits[:4]
	drain(t, m, m.loadGraph(true))
	if len(m.stage.commits) != 10 {
		t.Fatalf("expected 10 commits after filtered pagination, got %d", len(m.stage.commits))
	}
	if m.stage.lanes > 2 {
		t.Fatalf("paginated filtered TUI graph exploded to %d lanes, want <= 2", m.stage.lanes)
	}
}
