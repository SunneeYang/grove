package views

import (
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestPinnedCrossHostVisualIdentityAndWrapping(t *testing.T) {
	hostA := "Win Workstation A"
	hostB := "Win Workstation B"
	repoA := model.RepoSummary{
		Name:          "grove",
		Path:          `C:\work\grove`,
		Branch:        "feature/narrow-pinned",
		StagedCount:   1,
		UnstagedCount: 2,
		WorktreeCount: 3,
		Worktrees: []model.WorktreeInfo{
			{Path: `C:\work\grove`, Branch: "feature/narrow-pinned", IsMain: true},
			{Path: `C:\work\grove-wt2`, Branch: "wt2"},
			{Path: `C:\work\grove-wt3`, Branch: "wt3"},
		},
	}
	repoB := model.RepoSummary{
		Name:          "grove",
		Path:          `D:\work\grove`,
		Branch:        "main",
		Ahead:         1,
		WorktreeCount: 2,
		Worktrees: []model.WorktreeInfo{
			{Path: `D:\work\grove`, Branch: "main", IsMain: true},
			{Path: `D:\work\grove-wt2`, Branch: "wt2"},
		},
	}

	vm := ViewModel{
		UIFontSize:           18,
		MonoFontSize:         12,
		SelectedHostID:       "win-a",
		SelectedRepoPath:     repoA.Path,
		SelectedRepo:         &repoA,
		SelectedWorktreePath: repoA.Path,
		PinnedRepos: []PinnedRepoItem{
			{HostID: "win-a", HostName: hostA, HostKind: app.HostKindPeer, Repo: repoA},
			{HostID: "win-b", HostName: hostB, HostKind: app.HostKindSSH, Repo: repoB},
		},
		Hosts: []HostSection{
			{
				Meta:      app.HostMeta{ID: "win-a", Name: hostA, Kind: app.HostKindPeer, OS: "windows"},
				Status:    app.HostOnline,
				RepoCount: 1,
				Groups:    []GroupSection{{Name: "core", Repos: []model.RepoSummary{repoA}}},
			},
			{
				Meta:      app.HostMeta{ID: "win-b", Name: hostB, Kind: app.HostKindSSH, OS: "windows"},
				Status:    app.HostOnline,
				RepoCount: 1,
				Groups:    []GroupSection{{Name: "core", Repos: []model.RepoSummary{repoB}}},
			},
		},
		CollapsedHosts: map[string]bool{"win-a": true, "win-b": true},
		TotalRepos:     2,
		DirtyRepos:     1,
	}

	var selectedHost, selectedPath string
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		Root(vm, Actions{
			SelectHostRepo: func(hostID, path string) {
				selectedHost, selectedPath = hostID, path
			},
		}, splits)
	}, 960, 600)

	if untracked := tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads: %v", untracked)
	}

	// Both same-named pinned rows must exist and be distinct.
	rowA, okA := tester.AccessNamed("Pinned repository grove (" + hostA + ")")
	rowB, okB := tester.AccessNamed("Pinned repository grove (" + hostB + ")")
	if !okA || !okB {
		t.Fatalf("missing pinned rows: okA=%v okB=%v", okA, okB)
	}
	if rowA.Bounds.W <= 0 || rowA.Bounds.H <= 0 || rowB.Bounds.W <= 0 || rowB.Bounds.H <= 0 {
		t.Fatalf("invalid pinned row bounds: rowA=%+v rowB=%+v", rowA.Bounds, rowB.Bounds)
	}

	// Non-expandable worktree badges must be omitted on pinned rows (hosts below are collapsed).
	if tester.HasExactText("3wt") || tester.HasExactText("2wt") {
		t.Fatalf("pinned rows should omit non-expandable wt count; texts=%v", tester.Texts())
	}

	// Host badges must remain visible in narrow 960x600 / 18px mode (not dropped by narrow early return)
	// and carry the full host display name in their accessible tooltip description.
	badgeInfoA, foundA := tester.AccessNamed("Host " + hostA)
	badgeInfoB, foundB := tester.AccessNamed("Host " + hostB)
	if !foundA || !foundB {
		t.Fatalf("host badges hidden in narrow 960x600 18px layout: foundA=%v foundB=%v texts=%v", foundA, foundB, tester.Texts())
	}
	badgeA, badgeB := badgeInfoA.Bounds, badgeInfoB.Bounds
	if badgeA.W <= 0 || badgeA.H <= 0 || badgeB.W <= 0 || badgeB.H <= 0 {
		t.Fatalf("collapsed host badge bounds: badgeA=%+v badgeB=%+v", badgeA, badgeB)
	}
	if badgeInfoA.Description != hostA || badgeInfoB.Description != hostB {
		t.Fatalf("host badge tooltip descriptions = (%q, %q), want (%q, %q)", badgeInfoA.Description, badgeInfoB.Description, hostA, hostB)
	}

	// Wrapped layout geometry: badgeA sits below rowA title line and above rowB without clipping or overlap.
	if badgeA.Y < rowA.Bounds.Y+rowA.Bounds.H-1 {
		t.Fatalf("badgeA overlaps rowA title line: rowA=%+v badgeA=%+v", rowA.Bounds, badgeA)
	}
	if badgeA.Y+badgeA.H > rowB.Bounds.Y+1 {
		t.Fatalf("badgeA overlaps or clips into rowB: badgeA=%+v rowB=%+v", badgeA, rowB.Bounds)
	}
	if badgeB.Y < rowB.Bounds.Y+rowB.Bounds.H-1 {
		t.Fatalf("badgeB overlaps rowB title line: rowB=%+v badgeB=%+v", rowB.Bounds, badgeB)
	}

	// Virtual list row pitch must match the wrapped two-line row height.
	p := theme.ForAppearanceAndScale(false, 18, 12)
	wantWrappedH := max(float32(18), p.RepoRowHeight-6) + max(float32(20), p.FontCaption+8)
	gotPitch := rowB.Bounds.Y - rowA.Bounds.Y
	if gotPitch < wantWrappedH-1 || gotPitch > wantWrappedH+1 {
		t.Fatalf("wrapped pinned row pitch = %.1f, want %.1f (rowA=%+v rowB=%+v)", gotPitch, wantWrappedH, rowA.Bounds, rowB.Bounds)
	}

	// Hovering each host badge must expose the full host display name in a tooltip.
	countText := func(want string) int {
		n := 0
		for _, txt := range tester.Texts() {
			if txt == want {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name   string
		bounds ui.Rect
	}{
		{hostA, badgeA},
		{hostB, badgeB},
	} {
		before := countText(tc.name)
		tester.MoveTo(tc.bounds.Center())
		tester.Advance(time.Second)
		if after := countText(tc.name); after <= before {
			t.Fatalf("hovering %q badge did not display full-name tooltip (count %d -> %d)", tc.name, before, after)
		}
		// Move pointer away so the next tooltip is tested cleanly.
		tester.MoveTo(ui.Point{X: 950, Y: 590})
		tester.Advance(time.Second)
	}

	// Clicking the wrapped second line selects that host repository.
	tester.ClickAt(badgeB.Center())
	if selectedHost != "win-b" || selectedPath != repoB.Path {
		t.Fatalf("clicking wrapped host badge selected (%q, %q), want (%q, %q)", selectedHost, selectedPath, "win-b", repoB.Path)
	}

	// Repo explorer header remote host badge scales with FontCaption and stays bounded by pane width.
	col2Host, ok := tester.AccessNamed("Remote host " + hostA)
	if !ok || col2Host.Bounds.W <= 0 || col2Host.Description != "Remote host: "+hostA {
		t.Fatalf("repo explorer remote host badge = %+v (ok=%v)", col2Host, ok)
	}
	p12 := theme.ForAppearanceAndScale(false, 12, 12)
	p18 := theme.ForAppearanceAndScale(false, 18, 12)
	if w18, w12 := explorerHostBadgeMaxWidth(p18, 300, false, false), explorerHostBadgeMaxWidth(p12, 300, false, false); w18 <= w12 {
		t.Fatalf("explorer host badge max width did not scale with FontCaption: 12px=%.1f 18px=%.1f", w12, w18)
	}
	if bounded := explorerHostBadgeMaxWidth(p18, 170, true, false); bounded > 170*0.42+0.1 {
		t.Fatalf("explorer host badge max width %.1f exceeds narrow pane budget", bounded)
	}
	if s18, s12 := sidebarHostBadgeMaxWidth(p18, 360, false), sidebarHostBadgeMaxWidth(p12, 360, false); s18 <= s12 {
		t.Fatalf("sidebar host badge max width did not scale with FontCaption: 12px=%.1f 18px=%.1f", s12, s18)
	}
	if sBounded := sidebarHostBadgeMaxWidth(p18, 180, false); sBounded > 180*0.38+0.1 {
		t.Fatalf("sidebar host badge max width %.1f exceeds narrow pane budget", sBounded)
	}
}
