package views

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
)

func TestSidebarDeclutterHostScopeBarAndFlatten(t *testing.T) {
	// Single-host mode must NOT render the host scope bar.
	singleVM := sampleViewModel()
	singleVM.Hosts = []HostSection{{
		Meta:      app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
		Status:    app.HostOnline,
		Groups:    singleVM.Groups,
		RepoCount: 2,
	}}
	singleTester := ui.NewTester(func() { Root(singleVM, Actions{}) }, 1360, 860)
	if _, ok := singleTester.AccessNamed("Host Scope"); ok {
		t.Fatal("host switcher should not render in single-host mode")
	}
	if _, ok := singleTester.AccessNamed("All Hosts"); ok {
		t.Fatal("host scope bar should not render in single-host mode")
	}
	if untracked := singleTester.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked signal reads in single-host mode: %v", untracked)
	}

	localRepo := model.RepoSummary{Name: "alpha", Path: "/work/alpha", Group: "core", Branch: "main"}
	winRepo := model.RepoSummary{Name: "beta", Path: `C:\work\beta`, Group: "other", Branch: "dev", StagedCount: 1}
	makeMultiHostVM := func(dark bool, scope string) ViewModel {
		vm := sampleViewModel()
		vm.DarkMode = dark
		vm.HostScope = scope
		vm.Hosts = []HostSection{
			{
				Meta:      app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
				Status:    app.HostOnline,
				Groups:    []GroupSection{{Name: "core", Repos: []model.RepoSummary{localRepo}}},
				RepoCount: 1,
			},
			{
				Meta:       app.HostMeta{ID: "win-ws", Name: "Windows Box", Kind: app.HostKindPeer, OS: "windows"},
				Status:     app.HostOnline,
				Groups:     []GroupSection{{Name: "other", Repos: []model.RepoSummary{winRepo}}},
				RepoCount:  1,
				DirtyCount: 1,
			},
			{
				Meta:           app.HostMeta{ID: "linux-01", Name: "Build Server", Kind: app.HostKindSSH, OS: "linux"},
				Status:         app.HostReconnecting,
				RetryInSeconds: 5,
			},
		}
		vm.TotalRepos = 2
		if scope == "win-ws" {
			vm.TotalRepos = 1
		}
		return vm
	}

	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			vm := makeMultiHostVM(dark, "")
			state := ui.NewSignal(&vm)
			var gotScope string
			var scopeCalls int
			act := Actions{
				SetHostScope: func(id string) {
					gotScope = id
					scopeCalls++
					next := *state.Peek()
					next.HostScope = id
					if id == "win-ws" {
						next.TotalRepos = 1
					} else {
						next.TotalRepos = 2
					}
					next.SidebarRevision++
					state.Set(&next)
				},
			}
			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads: %v", mode, untracked)
			}

			// Unscoped trigger shows All Hosts summary without clear button or open popover.
			trigger, ok := tester.AccessNamed("Host Scope")
			if !ok {
				t.Fatalf("[%s] missing Host Scope trigger", mode)
			}
			if trigger.Bounds.H < 24 || trigger.Bounds.H > 32 {
				t.Fatalf("[%s] Host Scope trigger height = %v, want single-line ~28px", mode, trigger.Bounds.H)
			}
			if _, ok := tester.AccessNamed("Clear host scope"); ok {
				t.Fatalf("[%s] Clear host scope button should be hidden when unscoped", mode)
			}
			if _, ok := tester.AccessNamed("Scope Windows Box"); ok {
				t.Fatalf("[%s] popover host options should not be mounted before opening trigger", mode)
			}

			// Opening trigger mounts popover (<6 hosts omits filter input) and selecting a host scopes sidebar & closes popover.
			v6Click(t, tester, "Host Scope")
			if _, ok := tester.AccessNamed("Filter hosts"); ok {
				t.Fatalf("[%s] Filter hosts input should only render for 6+ hosts", mode)
			}
			v6Click(t, tester, "Scope Windows Box")
			if gotScope != "win-ws" || scopeCalls != 1 {
				t.Fatalf("[%s] gotScope=%q calls=%d, want win-ws/1", mode, gotScope, scopeCalls)
			}
			if _, ok := tester.AccessNamed("Scope Windows Box"); ok {
				t.Fatalf("[%s] popover should close after selecting a host", mode)
			}
			if _, ok := tester.AccessNamed("Clear host scope"); !ok {
				t.Fatalf("[%s] Clear host scope button should appear when scoped", mode)
			}
			fetchBtn, ok := tester.AccessNamed("Fetch All")
			if !ok || !strings.Contains(fetchBtn.Description, "Windows Box") {
				t.Fatalf("[%s] scoped Fetch tooltip = %q (ok=%v), want Windows Box", mode, fetchBtn.Description, ok)
			}

			// Re-opening popover and clicking All Hosts resets HostScope to "" and closes popover.
			v6Click(t, tester, "Host Scope")
			v6Click(t, tester, "All Hosts")
			if gotScope != "" || scopeCalls != 2 {
				t.Fatalf("[%s] gotScope=%q calls=%d, want ''/2", mode, gotScope, scopeCalls)
			}
			if _, ok := tester.AccessNamed("Clear host scope"); ok {
				t.Fatalf("[%s] Clear host scope button should disappear after selecting All Hosts", mode)
			}

			// One-click clear button (×) returns from scoped host to All Hosts.
			v6Click(t, tester, "Host Scope")
			v6Click(t, tester, "Scope Windows Box")
			v6Click(t, tester, "Clear host scope")
			if gotScope != "" || scopeCalls != 4 {
				t.Fatalf("[%s] clear button gotScope=%q calls=%d, want ''/4", mode, gotScope, scopeCalls)
			}
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads after host switcher interactions: %v", mode, untracked)
			}
		})
	}

	// Scoped flatten omits sidebarHost rows, flattens nested=false, and omits single "other" group.
	scopedVM := makeMultiHostVM(true, "win-ws")
	scopedNodes := flattenSidebarWithHidden(scopedVM, false)
	for _, n := range scopedNodes {
		if n.kind == sidebarHost {
			t.Fatalf("scoped flatten should omit sidebarHost row: %+v", n)
		}
		if n.kind == sidebarGroup && n.group.name == "other" {
			t.Fatalf("scoped flatten should omit single 'other' group: %+v", n)
		}
		if n.kind == sidebarRepo && n.nested {
			t.Fatalf("scoped repo should not be nested: %+v", n)
		}
	}
	if len(scopedNodes) != 1 || scopedNodes[0].kind != sidebarRepo || scopedNodes[0].repo.Path != winRepo.Path {
		t.Fatalf("scopedNodes = %+v, want single winRepo node", scopedNodes)
	}

	// Offline/reconnecting scoped host renders sidebarHostStatus directly.
	offlineScoped := makeMultiHostVM(true, "linux-01")
	offlineNodes := flattenSidebarWithHidden(offlineScoped, false)
	if len(offlineNodes) != 1 || offlineNodes[0].kind != sidebarHostStatus || offlineNodes[0].hostID != "linux-01" {
		t.Fatalf("offline scoped nodes = %+v, want single sidebarHostStatus for linux-01", offlineNodes)
	}
}

func TestSidebarHostSwitcherManyHostsAndFilter(t *testing.T) {
	makeHosts := func(count int) []HostSection {
		oses := []string{"darwin", "windows", "linux"}
		kinds := []app.HostKind{app.HostKindLocal, app.HostKindPeer, app.HostKindSSH}
		statuses := []app.HostStatus{app.HostOnline, app.HostOnline, app.HostReconnecting}
		hosts := make([]HostSection, count)
		for i := range count {
			id := fmt.Sprintf("host-%02d", i+1)
			name := fmt.Sprintf("Workstation %02d", i+1)
			if i == 0 {
				id = app.LocalHostID
				name = "This Mac"
			} else if i == 8 {
				id = "tokyo-gpu-09"
				name = "Tokyo GPU Rig"
			}
			repo := model.RepoSummary{Name: fmt.Sprintf("repo-%02d", i+1), Path: fmt.Sprintf("/work/repo-%02d", i+1), Group: "core", Branch: "main"}
			dirty := 0
			if i%3 == 1 {
				repo.StagedCount = 1
				dirty = 1
			}
			hosts[i] = HostSection{
				Meta:       app.HostMeta{ID: id, Name: name, Kind: kinds[i%len(kinds)], OS: oses[i%len(oses)]},
				Status:     statuses[i%len(statuses)],
				Groups:     []GroupSection{{Name: "core", Repos: []model.RepoSummary{repo}}},
				RepoCount:  1,
				DirtyCount: dirty,
			}
		}
		return hosts
	}

	// Verify 12 hosts occupies the exact same single fixed-height row as 2 hosts.
	twoVM := sampleViewModel()
	twoVM.Hosts = makeHosts(2)
	twoVM.TotalRepos = 2
	twoTester := ui.NewTester(func() { Root(twoVM, Actions{}) }, 1360, 860)
	twoTrigger, ok := twoTester.AccessNamed("Host Scope")
	if !ok {
		t.Fatal("missing Host Scope trigger for 2 hosts")
	}
	twoSearch, ok := twoTester.AccessNamed("Filter repositories")
	if !ok {
		t.Fatal("missing Filter repositories input for 2 hosts")
	}

	twelveVM := sampleViewModel()
	twelveVM.Hosts = makeHosts(12)
	twelveVM.TotalRepos = 12
	twelveTester := ui.NewTester(func() { Root(twelveVM, Actions{}) }, 1360, 860)
	twelveTrigger, ok := twelveTester.AccessNamed("Host Scope")
	if !ok {
		t.Fatal("missing Host Scope trigger for 12 hosts")
	}
	twelveSearch, ok := twelveTester.AccessNamed("Filter repositories")
	if !ok {
		t.Fatal("missing Filter repositories input for 12 hosts")
	}
	if twelveTrigger.Bounds.H != twoTrigger.Bounds.H {
		t.Fatalf("12-host trigger height = %v, 2-host trigger height = %v (must stay single fixed-height row)", twelveTrigger.Bounds.H, twoTrigger.Bounds.H)
	}
	if twelveSearch.Bounds.Y != twoSearch.Bounds.Y {
		t.Fatalf("12-host search Y = %v, 2-host search Y = %v (host switcher must not push sidebar down)", twelveSearch.Bounds.Y, twoSearch.Bounds.Y)
	}

	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.Hosts = makeHosts(12)
			vm.TotalRepos = 12
			state := ui.NewSignal(&vm)
			var gotScope string
			act := Actions{
				SetHostScope: func(id string) {
					gotScope = id
					next := *state.Peek()
					next.HostScope = id
					next.SidebarRevision++
					state.Set(&next)
				},
			}
			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] initial untracked reads: %v", mode, untracked)
			}

			// Open popover with 12 hosts: filter input renders and popover height is bounded.
			v6Click(t, tester, "Host Scope")
			if _, ok := tester.AccessNamed("Filter hosts"); !ok {
				t.Fatalf("[%s] expected Filter hosts search field for 12 hosts", mode)
			}
			popup, ok := tester.AccessNamed("Host Scope menu")
			if !ok {
				t.Fatalf("[%s] missing Host Scope menu popup", mode)
			}
			if popup.Bounds.H > 380 {
				t.Fatalf("[%s] Host Scope popover height = %v, want bounded scrollable popover", mode, popup.Bounds.H)
			}

			// Filter down to Tokyo GPU Rig and select it.
			v6Click(t, tester, "Filter hosts")
			tester.Type("tokyo")
			if _, ok := tester.AccessNamed("Scope This Mac"); ok {
				t.Fatalf("[%s] non-matching host should be filtered out", mode)
			}
			v6Click(t, tester, "Scope Tokyo GPU Rig")
			if gotScope != "tokyo-gpu-09" {
				t.Fatalf("[%s] gotScope = %q, want tokyo-gpu-09", mode, gotScope)
			}
			if _, ok := tester.AccessNamed("Host Scope menu"); ok {
				t.Fatalf("[%s] popover should close after selecting filtered host", mode)
			}

			// Reopening popover resets filter so all hosts are listed again.
			v6Click(t, tester, "Host Scope")
			if _, ok := tester.AccessNamed("Scope This Mac"); !ok {
				t.Fatalf("[%s] filter should reset on close so This Mac reappears", mode)
			}

			// Clicking Clear host scope (×) closes popover and returns to All Hosts.
			v6Click(t, tester, "Clear host scope")
			if gotScope != "" {
				t.Fatalf("[%s] clear button gotScope = %q, want empty", mode, gotScope)
			}
			if _, ok := tester.AccessNamed("Host Scope menu"); ok {
				t.Fatalf("[%s] clear button should close open popover", mode)
			}
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked reads after 12-host popover flow: %v", mode, untracked)
			}
		})
	}
}

func TestSidebarDeclutterConvergedWorktreesAndHoverAdd(t *testing.T) {
	singleWTRepo := model.RepoSummary{
		Name:          "solo",
		Path:          "/work/solo",
		Group:         "core",
		Branch:        "main",
		WorktreeCount: 1,
		Worktrees:     []model.WorktreeInfo{{Path: "/work/solo", Branch: "main", IsMain: true}},
	}
	multiWTRepo := model.RepoSummary{
		Name:          "multi",
		Path:          "/work/multi",
		Group:         "core",
		Branch:        "main",
		WorktreeCount: 2,
		Worktrees: []model.WorktreeInfo{
			{Path: "/work/multi", Branch: "main", IsMain: true},
			{Path: "/work/multi-feat", Branch: "feat/x"},
		},
	}

	vm := sampleViewModel()
	vm.Hosts = nil
	vm.Groups = []GroupSection{{Name: "core", Repos: []model.RepoSummary{singleWTRepo, multiWTRepo}}}
	vm.TotalRepos = 2
	vm.ExpandedRepos = map[string]bool{
		singleWTRepo.Path: true,
		multiWTRepo.Path:  true,
	}

	// Single-worktree repo must NOT expand; multi-worktree repo expands with isLastWT on last item and NO add-worktree row.
	nodes := flattenSidebar(vm)
	var soloWTs, multiWTs int
	for _, n := range nodes {
		if n.kind == sidebarWorktree && n.repo.Path == singleWTRepo.Path {
			soloWTs++
		}
		if n.kind == sidebarWorktree && n.repo.Path == multiWTRepo.Path {
			multiWTs++
			wantLast := n.worktree.Path == "/work/multi-feat"
			if n.isLastWT != wantLast {
				t.Fatalf("worktree %s isLastWT=%v, want %v", n.worktree.Path, n.isLastWT, wantLast)
			}
		}
	}
	if soloWTs != 0 {
		t.Fatalf("single-worktree repo expanded %d worktree nodes, want 0", soloWTs)
	}
	if multiWTs != 2 {
		t.Fatalf("multi-worktree repo expanded %d worktree nodes, want 2", multiWTs)
	}

	var selectedRepo string
	var createdWT bool
	act := Actions{
		SelectRepo:              func(p string) { selectedRepo = p },
		OpenCreateWorktreeModal: func() { createdWT = true },
	}
	tester := ui.NewTester(func() { Root(vm, act) }, 1360, 860)
	if tester.HasText("+ New Worktree") {
		t.Fatal("permanent '+ New Worktree' row should be removed")
	}
	// Clean unhovered row does not reserve space for New Worktree action.
	if _, ok := tester.AccessNamed("New Worktree…"); ok {
		t.Fatal("New Worktree… hover action should not be mounted when unhovered")
	}
	// Only 1 disclosure chevron ("Toggle worktrees") for multi; none for solo.
	toggleCount := 0
	for _, node := range tester.AccessAll() {
		if node.Name == "Toggle worktrees" {
			toggleCount++
		}
	}
	if toggleCount != 1 {
		t.Fatalf("Toggle worktrees button count = %d, want 1", toggleCount)
	}

	// Hovering solo repo reveals the compact '+' New Worktree action.
	soloNode, ok := tester.AccessNamed("Repository solo")
	if !ok {
		t.Fatal("missing Repository solo button")
	}
	tester.MoveTo(soloNode.Bounds.Center())
	v6Click(t, tester, "New Worktree…")
	if selectedRepo != singleWTRepo.Path || !createdWT {
		t.Fatalf("hover New Worktree got selected=%q created=%v", selectedRepo, createdWT)
	}
}

func TestSidebarDeclutterPinnedHiddenSortAndCollapse(t *testing.T) {
	alpha := model.RepoSummary{Name: "alpha", Path: "/work/alpha", Group: "core", Branch: "main"}
	beta := model.RepoSummary{Name: "beta", Path: "/work/beta", Group: "tools", Branch: "dev", StagedCount: 1}
	hiddenDir := app.HiddenEntry{HostID: app.LocalHostID, Value: "archive", Label: "archive", IsDir: true}
	hiddenRepo := app.HiddenEntry{HostID: app.LocalHostID, Value: "/work/legacy", Label: "legacy", IsDir: false}

	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.Groups.PinnedRepos = []string{alpha.Path}

			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.Config = cfg
			vm.Hosts = nil
			vm.Groups = []GroupSection{
				{Name: "core", Repos: []model.RepoSummary{alpha}},
				{Name: "tools", Repos: []model.RepoSummary{beta}},
			}
			vm.PinnedRepos = []PinnedRepoItem{
				{HostID: app.LocalHostID, HostName: "Local", HostKind: app.HostKindLocal, Repo: alpha},
			}
			vm.HiddenEntries = []app.HiddenEntry{hiddenDir, hiddenRepo}
			vm.TotalRepos = 2
			vm.RepoSort = config.RepoSortGroup
			vm.CollapsedGroups = map[string]bool{}
			vm.ExpandedRepos = map[string]bool{}
			vm.SidebarRevision = 1

			state := ui.NewSignal(&vm)
			var (
				selectedRepo    string
				sortMode        string
				collapsedAll    bool
				expandedAll     bool
				unhidden        app.HiddenEntry
				pinnedHost, pin string
				hiddenHost, hid string
				hidDirHost, dir string
			)
			act := Actions{
				SelectRepo: func(p string) { selectedRepo = p },
				SetRepoSort: func(m string) {
					sortMode = m
					next := *state.Peek()
					next.RepoSort = m
					next.SidebarRevision++
					state.Set(&next)
				},
				CollapseAllSidebar: func() {
					collapsedAll = true
					next := *state.Peek()
					next.CollapsedGroups = map[string]bool{"core": true, "tools": true}
					next.SidebarRevision++
					state.Set(&next)
				},
				ExpandAllSidebar: func() {
					expandedAll = true
					next := *state.Peek()
					next.CollapsedGroups = map[string]bool{}
					next.SidebarRevision++
					state.Set(&next)
				},
				UnhideEntry: func(e app.HiddenEntry) { unhidden = e },
				TogglePinRepo: func(h, p string) {
					pinnedHost, pin = h, p
				},
				HideRepo: func(h, p string) {
					hiddenHost, hid = h, p
				},
				HideDir: func(h, d string) {
					hidDirHost, dir = h, d
				},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads: %v", mode, untracked)
			}

			// Pinned section renders and selects repo on click.
			if !tester.HasText("PINNED") {
				t.Fatalf("[%s] missing PINNED section header", mode)
			}
			v6Click(t, tester, "Pinned repository alpha")
			if selectedRepo != alpha.Path {
				t.Fatalf("[%s] pinned click selected %q, want %q", mode, selectedRepo, alpha.Path)
			}

			// Repo context menu: Unpin on pinned repo, Hide Repository on beta.
			v6RightClick(t, tester, "Pinned repository alpha")
			if err := tester.ChooseMenuItem("Unpin Repository"); err != nil {
				t.Fatalf("[%s] ChooseMenuItem(Unpin Repository): %v (menu=%v)", mode, err, tester.Menu())
			}
			if pinnedHost != app.LocalHostID || pin != alpha.Path {
				t.Fatalf("[%s] TogglePinRepo got (%q, %q)", mode, pinnedHost, pin)
			}
			v6RightClick(t, tester, "Repository beta")
			if err := tester.ChooseMenuItem("Hide Repository"); err != nil {
				t.Fatalf("[%s] ChooseMenuItem(Hide Repository): %v (menu=%v)", mode, err, tester.Menu())
			}
			if hiddenHost != app.LocalHostID || hid != beta.Path {
				t.Fatalf("[%s] HideRepo got (%q, %q)", mode, hiddenHost, hid)
			}

			// Group context menu: Hide Directory / Group.
			v6RightClick(t, tester, "TOOLS")
			if err := tester.ChooseMenuItem("Hide Directory / Group"); err != nil {
				t.Fatalf("[%s] ChooseMenuItem(Hide Directory / Group): %v (menu=%v)", mode, err, tester.Menu())
			}
			if hidDirHost != app.LocalHostID || dir != "tools" {
				t.Fatalf("[%s] HideDir got (%q, %q)", mode, hidDirHost, dir)
			}

			// Sort toggle switches group -> active -> group.
			v6Click(t, tester, "Sort by activity (dirty/behind first)")
			if sortMode != config.RepoSortActive {
				t.Fatalf("[%s] sortMode = %q, want %q", mode, sortMode, config.RepoSortActive)
			}
			v6Click(t, tester, "Sort by group (default)")
			if sortMode != config.RepoSortGroup {
				t.Fatalf("[%s] sortMode = %q, want %q", mode, sortMode, config.RepoSortGroup)
			}

			// Collapse All -> Expand All toggle.
			v6Click(t, tester, "Collapse All Groups")
			if !collapsedAll {
				t.Fatalf("[%s] CollapseAllSidebar did not fire", mode)
			}
			v6Click(t, tester, "Expand All Groups")
			if !expandedAll {
				t.Fatalf("[%s] ExpandAllSidebar did not fire", mode)
			}

			// Hidden (2) drawer starts collapsed; expands on click; Unhide fires exact HiddenEntry.
			if !tester.HasText("HIDDEN (2)") {
				t.Fatalf("[%s] missing HIDDEN (2) drawer header", mode)
			}
			if tester.HasText("archive") {
				t.Fatalf("[%s] hidden entries should be collapsed initially", mode)
			}
			v6Click(t, tester, "Hidden (2)")
			if !tester.HasText("archive") || !tester.HasText("legacy") {
				t.Fatalf("[%s] hidden entries did not appear after expanding drawer", mode)
			}
			v6Click(t, tester, "Unhide legacy")
			if unhidden != hiddenRepo {
				t.Fatalf("[%s] UnhideEntry got %+v, want %+v", mode, unhidden, hiddenRepo)
			}

			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads after interactions: %v", mode, untracked)
			}
		})
	}

	// Even when all repos are hidden (no visible groups), Hidden (N) drawer stays accessible.
	allHiddenVM := sampleViewModel()
	allHiddenVM.Hosts = nil
	allHiddenVM.Groups = nil
	allHiddenVM.PinnedRepos = nil
	allHiddenVM.TotalRepos = 0
	allHiddenVM.HiddenEntries = []app.HiddenEntry{hiddenRepo}
	allHiddenTester := ui.NewTester(func() { Root(allHiddenVM, Actions{}) }, 1360, 860)
	if !allHiddenTester.HasText("HIDDEN (1)") {
		t.Fatal("Hidden (1) drawer must remain accessible when all repos are hidden")
	}
}
