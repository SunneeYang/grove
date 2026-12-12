package history

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	"grove/internal/core/model"
)

func TestBuildGraphFilteredMergeAndGaps(t *testing.T) {
	for _, parents := range [][]string{{"visible", "missing"}, {"missing", "visible"}} {
		commits := []model.CommitItem{
			{Hash: "merge", Parents: slices.Clone(parents)},
			{Hash: "unrelated", Parents: []string{"a", "b"}},
			{Hash: "visible", Parents: []string{"base"}},
			{Hash: "base"},
		}
		if width := BuildGraphFiltered(commits, "merge"); width != 2 {
			t.Fatalf("width = %d, want 2", width)
		}
		if !slices.Equal(commits[0].Parents, parents) || !slices.Equal(commits[1].Parents, []string{"a", "b"}) {
			t.Fatal("filter rewrote real merge parents")
		}
		assertGraphRow(t, commits[0], model.CommitGraphRow{
			ActiveLanes: 1, IsMerge: true, IsHead: true, Disconnected: true, Outgoing: []model.GraphEdge{{}},
		})
		assertGraphRow(t, commits[1], model.CommitGraphRow{
			Lane: 1, Color: 1, ActiveLanes: 2, IsMerge: true, Disconnected: true, Passing: []model.GraphEdge{{}},
		})
		assertGraphRow(t, commits[2], model.CommitGraphRow{
			ActiveLanes: 1, Incoming: []model.GraphEdge{{}}, Outgoing: []model.GraphEdge{{}},
		})
		assertGraphRails(t, commits)
	}
}

func TestBuildGraphFilteredPaginationAndReset(t *testing.T) {
	commits := []model.CommitItem{
		{Hash: "tip", Parents: []string{"middle"}},
		{Hash: "middle", Parents: []string{"base"}},
		{Hash: "base"},
	}
	BuildGraphFiltered(commits[:1], "")
	assertGraphRow(t, commits[0], model.CommitGraphRow{ActiveLanes: 1, Disconnected: true})
	BuildGraphFiltered(commits[:2], "")
	assertGraphRow(t, commits[0], model.CommitGraphRow{ActiveLanes: 1, Outgoing: []model.GraphEdge{{}}})
	assertGraphRow(t, commits[1], model.CommitGraphRow{ActiveLanes: 1, Incoming: []model.GraphEdge{{}}, Disconnected: true})
	assertGraphRails(t, commits[:2])

	// Clearing the filter restores the edge to the next, still unloaded page.
	BuildGraph(commits[:2], "")
	assertGraphRow(t, commits[1], model.CommitGraphRow{
		ActiveLanes: 1, Incoming: []model.GraphEdge{{}}, Outgoing: []model.GraphEdge{{}},
	})
	BuildGraph(commits, "")
	assertGraphRails(t, commits)
}

func TestBuildGraphFilteredSparseBranches(t *testing.T) {
	commits := make([]model.CommitItem, 256)
	for i := range commits {
		commits[i] = model.CommitItem{
			Hash:    fmt.Sprintf("hit-%d", i),
			Parents: []string{fmt.Sprintf("branch-%d-gap-%d", i%16, i)},
		}
	}
	if width := BuildGraphFiltered(commits, ""); width != 1 {
		t.Fatalf("sparse graph width = %d, want 1", width)
	}
	for _, c := range commits {
		g := c.Graph
		if g.Lane != 0 || !g.Disconnected || len(g.Passing)+len(g.Incoming)+len(g.Outgoing) != 0 {
			t.Fatalf("unexpected lane or fabricated edge at %s: %+v", c.Hash, g)
		}
	}
}

func TestBuildGraphLinearAndIndependentRoots(t *testing.T) {
	t.Parallel()
	commits := []model.CommitItem{
		{Hash: "tip", Parents: []string{"root"}},
		{Hash: "root"},
		{Hash: "unrelated", Refs: []string{"tag: HEAD", "heads/HEAD"}},
	}
	if width := BuildGraph(commits, "tip"); width != 1 {
		t.Fatalf("width = %d, want 1", width)
	}
	assertGraphRow(t, commits[0], model.CommitGraphRow{
		ActiveLanes: 1, IsHead: true, Outgoing: []model.GraphEdge{{}},
	})
	assertGraphRow(t, commits[1], model.CommitGraphRow{
		ActiveLanes: 1, Incoming: []model.GraphEdge{{}},
	})
	assertGraphRow(t, commits[2], model.CommitGraphRow{ActiveLanes: 1, Color: 1})
	if width := BuildGraph(nil, ""); width != 0 {
		t.Fatalf("empty graph width = %d", width)
	}
}

func TestBuildGraphMergeIntoExistingLane(t *testing.T) {
	t.Parallel()
	commits := []model.CommitItem{
		{Hash: "topic-tip", Parents: []string{"topic"}},
		{Hash: "merge", Parents: []string{"main", "topic"}, Refs: []string{"HEAD -> main"}},
		{Hash: "topic", Parents: []string{"base"}},
		{Hash: "main", Parents: []string{"base"}},
		{Hash: "base"},
	}
	if width := BuildGraph(commits, ""); width != 2 {
		t.Fatalf("width = %d, want 2", width)
	}
	assertGraphRow(t, commits[1], model.CommitGraphRow{
		Lane: 1, Color: 1, ActiveLanes: 2, IsHead: true, IsMerge: true,
		Passing: []model.GraphEdge{{}},
		Outgoing: []model.GraphEdge{
			{FromLane: 1, ToLane: 1, Color: 1},
			{FromLane: 1, ToLane: 0, Color: 0, IsMerge: true},
		},
	})
	assertGraphRow(t, commits[2], model.CommitGraphRow{
		ActiveLanes: 2, Incoming: []model.GraphEdge{{}}, Outgoing: []model.GraphEdge{{}},
		Passing: []model.GraphEdge{{FromLane: 1, ToLane: 1, Color: 1}},
	})
	assertGraphRow(t, commits[4], model.CommitGraphRow{
		ActiveLanes: 2, Incoming: []model.GraphEdge{{}, {FromLane: 1, ToLane: 0, Color: 1, IsMerge: true}},
	})
}

func TestBuildGraphOctopusPaginationAndLaneColors(t *testing.T) {
	t.Parallel()
	commits := []model.CommitItem{
		{Hash: "octopus", Parents: []string{"main", "a", "b", "c"}, Refs: []string{"HEAD"}},
		{Hash: "b", Parents: []string{"b-base"}},
		{Hash: "a", Parents: []string{"base"}},
		{Hash: "c", Parents: []string{"base"}},
		{Hash: "b-base", Parents: []string{"base"}},
		{Hash: "main", Parents: []string{"base"}},
		{Hash: "base"},
	}
	page := slices.Clone(commits[:3])
	rest := slices.Clone(commits[3:])
	BuildGraph(page, "")
	BuildGraph(rest, "")
	firstRow := page[0].Graph
	combined := append(page, rest...)
	if width := BuildGraph(combined, ""); width != 4 || BuildGraph(commits, "") != 4 {
		t.Fatalf("unexpected octopus width: %d", width)
	}
	if !reflect.DeepEqual(combined, commits) || !reflect.DeepEqual(firstRow, combined[0].Graph) {
		t.Fatalf("recomputing after pagination changed the layout: %#v", combined)
	}
	assertGraphRow(t, combined[0], model.CommitGraphRow{
		ActiveLanes: 4, IsMerge: true, IsHead: true, Outgoing: []model.GraphEdge{
			{}, {ToLane: 1, Color: 1, IsMerge: true}, {ToLane: 2, Color: 2, IsMerge: true}, {ToLane: 3, Color: 3, IsMerge: true},
		},
	})
	b := model.GraphEdge{FromLane: 2, ToLane: 2, Color: 2}
	assertGraphRow(t, combined[4], model.CommitGraphRow{
		Lane: 2, Color: 2, ActiveLanes: 4, Incoming: []model.GraphEdge{b}, Outgoing: []model.GraphEdge{b},
		Passing: []model.GraphEdge{{}, {FromLane: 1, ToLane: 1, Color: 1}, {FromLane: 3, ToLane: 3, Color: 3}},
	})
	assertGraphRow(t, combined[6], model.CommitGraphRow{
		ActiveLanes: 4, Incoming: []model.GraphEdge{
			{}, {FromLane: 1, Color: 1, IsMerge: true}, {FromLane: 2, Color: 2, IsMerge: true}, {FromLane: 3, Color: 3, IsMerge: true},
		},
	})
}

func TestBuildGraphInterleavedBranchesKeepDistinctColors(t *testing.T) {
	t.Parallel()
	commits := []model.CommitItem{
		{Hash: "merge", Parents: []string{"main", "a", "b", "c", "d", "e"}, Refs: []string{"HEAD"}},
		{Hash: "c", Parents: []string{"c-base"}},
		{Hash: "a", Parents: []string{"a-base"}},
		{Hash: "independent-1"},
		{Hash: "e", Parents: []string{"e-base"}},
		{Hash: "independent-2"},
		{Hash: "b", Parents: []string{"b-base"}},
		{Hash: "independent-3"},
		{Hash: "d", Parents: []string{"d-base"}},
		{Hash: "main", Parents: []string{"main-base"}},
		{Hash: "c-base", Parents: []string{"base"}},
		{Hash: "main-base", Parents: []string{"base"}},
		{Hash: "e-base", Parents: []string{"base"}},
		{Hash: "a-base", Parents: []string{"base"}},
		{Hash: "d-base", Parents: []string{"base"}},
		{Hash: "b-base", Parents: []string{"base"}},
		{Hash: "base"},
	}
	if width := BuildGraph(commits, ""); width != 7 {
		t.Fatalf("width = %d, want 7", width)
	}
	for lane, edge := range commits[0].Graph.Outgoing {
		want := model.GraphEdge{ToLane: lane, Color: lane, IsMerge: lane != 0}
		if edge != want {
			t.Errorf("initial branch edge = %+v, want %+v", edge, want)
		}
	}
	wantColors := []int{0, 3, 1, 6, 5, 7, 2, 6, 4, 0, 3, 0, 5, 1, 4, 2, 0}
	for i, commit := range commits {
		if commit.Graph.Color != wantColors[i] {
			t.Errorf("%s has color %d, want %d", commit.Hash, commit.Graph.Color, wantColors[i])
		}
	}
	assertGraphRails(t, commits)
}

func TestBuildGraphAvoidsAdjacentColorWhenPaletteIsFull(t *testing.T) {
	t.Parallel()
	parents := []string{"main", "a", "b", "c", "d", "e", "f", "g"}
	commits := []model.CommitItem{{Hash: "merge", Parents: parents, Refs: []string{"HEAD"}}}
	for _, hash := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
		commits = append(commits, model.CommitItem{Hash: hash})
	}
	for _, hash := range parents {
		commits = append(commits, model.CommitItem{Hash: hash})
	}
	if width := BuildGraph(commits, ""); width != 9 {
		t.Fatalf("width = %d, want 9", width)
	}
	for i, commit := range commits[1:9] {
		if want := i % 7; commit.Graph.Lane != 8 || commit.Graph.Color != want {
			t.Errorf("%s has graph %+v, want lane 8 and color %d", commit.Hash, commit.Graph, want)
		}
	}
	assertGraphRails(t, commits)
}

func assertGraphRails(t *testing.T, commits []model.CommitItem) {
	t.Helper()
	var previous map[int]int
	for _, commit := range commits {
		row := commit.Graph
		if row.Lane < 0 || row.Lane >= row.ActiveLanes || row.Color < 0 || row.Color >= 8 {
			t.Fatalf("%s has invalid graph row %+v", commit.Hash, row)
		}
		top, bottom := make(map[int]int), make(map[int]int)
		add := func(rails map[int]int, lane, color int) {
			t.Helper()
			if prior, exists := rails[lane]; exists && prior != color {
				t.Fatalf("%s has mismatched colors %d and %d in lane %d", commit.Hash, prior, color, lane)
			}
			rails[lane] = color
		}
		for _, edges := range [][]model.GraphEdge{row.Incoming, row.Passing, row.Outgoing} {
			for _, edge := range edges {
				if edge.FromLane < 0 || edge.FromLane >= row.ActiveLanes ||
					edge.ToLane < 0 || edge.ToLane >= row.ActiveLanes || edge.Color < 0 || edge.Color >= 8 {
					t.Fatalf("%s has invalid edge %+v in graph row %+v", commit.Hash, edge, row)
				}
			}
		}
		for _, edge := range row.Incoming {
			if edge.ToLane != row.Lane || (edge.FromLane == row.Lane && edge.Color != row.Color) {
				t.Errorf("%s has incoming edge %+v inconsistent with node %+v", commit.Hash, edge, row)
			}
			add(top, edge.FromLane, edge.Color)
		}
		for _, edge := range row.Passing {
			add(top, edge.FromLane, edge.Color)
			add(bottom, edge.ToLane, edge.Color)
		}
		for _, edge := range row.Outgoing {
			if edge.FromLane != row.Lane || (edge.ToLane == row.Lane && edge.Color != row.Color) {
				t.Errorf("%s has outgoing edge %+v inconsistent with node %+v", commit.Hash, edge, row)
			}
			add(bottom, edge.ToLane, edge.Color)
		}
		if !maps.Equal(top, previous) {
			t.Errorf("%s has top rails %v, previous row ends with %v", commit.Hash, top, previous)
		}
		previous = bottom
	}
	if len(previous) != 0 {
		t.Errorf("last row has unterminated rails %v", previous)
	}
}

func assertGraphRow(t *testing.T, commit model.CommitItem, want model.CommitGraphRow) {
	t.Helper()
	if commit.Graph == nil || !reflect.DeepEqual(*commit.Graph, want) {
		t.Fatalf("graph row for %s = %+v, want %+v", commit.Hash, commit.Graph, want)
	}
}
