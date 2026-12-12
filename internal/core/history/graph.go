package history

import (
	"strings"

	"grove/internal/core/model"
)

// BuildGraph lays out commits in descendants-first order and replaces their graph rows.
// Call it again with the combined slice when appending pages.
func BuildGraph(commits []model.CommitItem, headSHA string) int {
	return buildGraph(commits, headSHA, nil)
}

// BuildGraphFiltered draws only direct parent links within the displayed results.
// Rebuild with all loaded pages to reconnect newly visible parents.
func BuildGraphFiltered(commits []model.CommitItem, headSHA string) int {
	remaining := make(map[string]bool, len(commits))
	for i := range commits {
		remaining[commits[i].Hash] = true
	}
	return buildGraph(commits, headSHA, remaining)
}

func buildGraph(commits []model.CommitItem, headSHA string, remaining map[string]bool) (maxLanes int) {
	const laneColorCount = 8
	type lane struct {
		parent string
		color  int
	}
	var lanes []lane
	nextColor := 0
	var byParent map[string]int
	var visibleParents []string
	rows := make([]model.CommitGraphRow, len(commits))
	for i := range commits {
		commit := &commits[i]
		row := &rows[i]
		row.Lane = -1
		row.IsMerge = len(commit.Parents) > 1
		row.IsHead = headSHA != "" && commit.Hash == headSHA
		for _, ref := range commit.Refs {
			row.IsHead = row.IsHead || ref == "HEAD" || strings.HasPrefix(ref, "HEAD -> ")
		}

		parents := commit.Parents
		if remaining != nil {
			// SHA search can put a matching parent before its child.
			delete(remaining, commit.Hash)
			visibleParents = visibleParents[:0]
			for _, parent := range parents {
				if remaining[parent] {
					visibleParents = append(visibleParents, parent)
				} else {
					row.Disconnected = true
				}
			}
			parents = visibleParents
		}

		if row.IsMerge {
			if byParent == nil {
				byParent = make(map[string]int, len(lanes)+len(parents))
			} else {
				clear(byParent)
			}
		}
		var usedColors [laneColorCount]bool
		for column, active := range lanes {
			if active.parent == "" {
				continue
			}
			if active.parent != commit.Hash {
				usedColors[active.color] = true
				if row.IsMerge {
					if _, exists := byParent[active.parent]; !exists {
						byParent[active.parent] = column
					}
				}
				if row.Passing == nil {
					row.Passing = make([]model.GraphEdge, 0, len(lanes)-column)
				}
				row.Passing = append(row.Passing, model.GraphEdge{FromLane: column, ToLane: column, Color: active.color})
				continue
			}
			duplicate := row.Lane >= 0
			if !duplicate {
				row.Lane, row.Color = column, active.color
				usedColors[active.color] = true
			} else {
				lanes[column] = lane{}
			}
			row.Incoming = append(row.Incoming, model.GraphEdge{
				FromLane: column, ToLane: row.Lane, Color: active.color, IsMerge: duplicate,
			})
		}

		free := 0
		allocate := func(parent string) int {
			for free < len(lanes) && lanes[free].parent != "" {
				free++
			}
			for range laneColorCount {
				if !usedColors[nextColor%laneColorCount] {
					break
				}
				nextColor++
			}
			if usedColors[nextColor%laneColorCount] {
				// Once the palette is full, keep neighboring rails distinct.
				var adjacent [laneColorCount]bool
				if free > 0 && lanes[free-1].parent != "" {
					adjacent[lanes[free-1].color] = true
				}
				for _, active := range lanes[free:] {
					if active.parent != "" {
						adjacent[active.color] = true
						break
					}
				}
				for adjacent[nextColor%laneColorCount] {
					nextColor++
				}
			}
			active := lane{parent: parent, color: nextColor % laneColorCount}
			usedColors[active.color] = true
			nextColor++
			if free == len(lanes) {
				lanes = append(lanes, active)
			} else {
				lanes[free] = active
			}
			return free
		}
		if row.Lane < 0 {
			row.Lane = allocate(commit.Hash)
			row.Color = lanes[row.Lane].color
		}
		if len(parents) == 0 {
			lanes[row.Lane] = lane{}
		} else {
			primary := parents[0]
			lanes[row.Lane].parent = primary
			if row.IsMerge {
				if column, exists := byParent[primary]; !exists || row.Lane < column {
					byParent[primary] = row.Lane
				}
			}
			row.Outgoing = make([]model.GraphEdge, 0, len(parents))
			row.Outgoing = append(row.Outgoing, model.GraphEdge{FromLane: row.Lane, ToLane: row.Lane, Color: row.Color})
			for _, parent := range parents[1:] {
				column, exists := byParent[parent]
				if !exists {
					column = allocate(parent)
					byParent[parent] = column
				}
				row.Outgoing = append(row.Outgoing, model.GraphEdge{
					FromLane: row.Lane, ToLane: column, Color: lanes[column].color, IsMerge: true,
				})
			}
		}

		row.ActiveLanes = len(lanes)
		maxLanes = max(maxLanes, row.ActiveLanes)
		commit.Graph = row
		for len(lanes) > 0 && lanes[len(lanes)-1].parent == "" {
			lanes = lanes[:len(lanes)-1]
		}
	}
	return maxLanes
}
