package main

import (
	"context"
	"fmt"
	"testing"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/core/history"
	"grove/internal/core/model"
)

type filteredHistoryFixture struct{ app.HistoryService }

func (filteredHistoryFixture) ListCommits(_ context.Context, _ string, q history.CommitQuery) ([]model.CommitItem, error) {
	items := make([]model.CommitItem, min(q.Limit, commitPageSize+1-q.Skip))
	for i := range items {
		n := i + q.Skip
		parent := fmt.Sprintf("missing-%d", n)
		if n == commitPageSize-1 {
			parent = fmt.Sprintf("hit-%d", n+1)
		}
		items[i] = model.CommitItem{Hash: fmt.Sprintf("hit-%d", n), Parents: []string{parent}}
	}
	history.BuildGraphFiltered(items, "")
	return items, nil
}

func TestFilteredHistoryRebuildsDisplayedPages(t *testing.T) {
	for _, search := range []string{"needle", "author:Alice", "path:notes.txt"} {
		t.Run(search, func(t *testing.T) {
			c := &Controller{ctx: t.Context(), vm: views.ViewModel{
				MiddleTab: views.TabHistory, CommitSearch: search, SelectedCommitHash: "hit-0",
			}}
			c.services.Store(&app.Services{History: filteredHistoryFixture{}})
			c.change(func() { c.loadHistoryLocked(true, "") })
			c.jobs.Wait()
			first := c.vm.Commits
			if len(first) != commitPageSize || !c.vm.HasMoreCommits || !first[commitPageSize-1].Graph.Disconnected {
				t.Fatal("first page drew an edge into the hidden lookahead item")
			}
			c.loadMoreCommits()
			c.jobs.Wait()
			all := c.vm.Commits
			if len(all) != commitPageSize+1 || c.vm.HasMoreCommits || c.vm.CommitMaxLanes != 1 {
				t.Fatalf("got %d commits, more=%t, lanes=%d", len(all), c.vm.HasMoreCommits, c.vm.CommitMaxLanes)
			}
			before, after := all[commitPageSize-1].Graph, all[commitPageSize].Graph
			if before.Disconnected || len(before.Outgoing) != 1 || len(after.Incoming) != 1 || !after.Disconnected {
				t.Fatalf("page boundary was not reconnected: %+v, %+v", before, after)
			}
		})
	}
}
