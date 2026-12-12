package views

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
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
	if _, ok := singleTester.AccessNamed("All Hosts"); ok {
		t.Fatal("host scope switcher should not render in single-host mode")
	}
	if _, ok := singleTester.AccessNamed("Host Scope"); ok {
		t.Fatal("host scope switcher should not render in single-host mode")
	}
	if !singleTester.HasExactText("REPOS") {
		t.Fatal("single-host mode should keep REPOS header")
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
			var addMode AddComputerMode
			var addCalls int
			var settingsTab SettingsTab
			var settingsCalls int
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
				OpenAddComputer: func(m AddComputerMode) {
					addMode = m
					addCalls++
				},
				OpenSettings: func(tab SettingsTab) {
					settingsTab = tab
					settingsCalls++
				},
			}
			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads: %v", mode, untracked)
			}

			// Wrapping Host Scope Pills row must be gone; switcher sits in SubHeaderHeight bar.
			if _, ok := tester.AccessNamed("Scope Windows Box"); ok {
				t.Fatalf("[%s] legacy wrapping host scope pill should be removed", mode)
			}
			if tester.HasExactText("1·1") {
				t.Fatalf("[%s] host row should not concatenate total and dirty counts as 1·1", mode)
			}
			switcher, ok := tester.AccessNamed("Host Scope")
			if !ok {
				t.Fatalf("[%s] missing Host Scope switcher button in sidebar header", mode)
			}
			searchField, ok := tester.AccessNamed("Filter repositories")
			if !ok {
				t.Fatalf("[%s] missing Filter repositories search field", mode)
			}
			if searchField.Bounds.Y-switcher.Bounds.Y > 44 {
				t.Fatalf("[%s] search field pushed too far down (switcher.Y=%.1f search.Y=%.1f)", mode, switcher.Bounds.Y, searchField.Bounds.Y)
			}

			// Clicking Host Scope switcher opens menu with human-readable counts & management actions.
			v6Click(t, tester, "Host Scope")
			for _, want := range []string{"All Hosts", "2 repos", "Windows Box", "1 repo, 1 dirty", "+ Add Computer…", "Remote Settings…"} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] Host Scope popover missing %q (texts=%v)", mode, want, tester.Texts())
				}
			}
			v6Click(t, tester, "Windows Box")
			if gotScope != "win-ws" || scopeCalls != 1 {
				t.Fatalf("[%s] gotScope=%q calls=%d, want win-ws/1", mode, gotScope, scopeCalls)
			}

			// Sync popover reflects scoped host batch labels.
			syncBtn, ok := tester.AccessNamed("Sync")
			if !ok || !strings.Contains(syncBtn.Description, "Windows Box") {
				t.Fatalf("[%s] scoped Sync tooltip = %q (ok=%v), want Windows Box", mode, syncBtn.Description, ok)
			}
			v6Click(t, tester, "Sync")
			if !tester.HasText("Fetch Windows Box (1)") || !tester.HasText("Pull Windows Box FF-Only (1)") {
				t.Fatalf("[%s] Sync menu missing scoped batch items: %v", mode, tester.Texts())
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()

			// Switching back to All Hosts via switcher resets HostScope to "".
			v6Click(t, tester, "Host Scope")
			v6Click(t, tester, "All Hosts")
			if gotScope != "" || scopeCalls != 2 {
				t.Fatalf("[%s] gotScope=%q calls=%d, want ''/2", mode, gotScope, scopeCalls)
			}

			// Hovering a host row in All Hosts mode reveals Focus action.
			winHostBtn, ok := tester.AccessNamed("Host Windows Box")
			if !ok {
				t.Fatalf("[%s] missing Host Windows Box row", mode)
			}
			tester.MoveTo(winHostBtn.Bounds.Center())
			v6Click(t, tester, "Focus Windows Box")
			if gotScope != "win-ws" || scopeCalls != 3 {
				t.Fatalf("[%s] hover Focus gotScope=%q calls=%d, want win-ws/3", mode, gotScope, scopeCalls)
			}

			// Host Scope menu management shortcuts wire to Add Computer and Remote Settings.
			v6Click(t, tester, "Host Scope")
			v6Click(t, tester, "+ Add Computer…")
			if addCalls != 1 || addMode != AddComputerPeer {
				t.Fatalf("[%s] OpenAddComputer calls=%d mode=%v", mode, addCalls, addMode)
			}
			v6Click(t, tester, "Host Scope")
			v6Click(t, tester, "Remote Settings…")
			if settingsCalls != 1 || settingsTab != SettingsRemote {
				t.Fatalf("[%s] OpenSettings calls=%d tab=%v", mode, settingsCalls, settingsTab)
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

			// Consolidated View options popover: Sort by Activity -> Sort by Group, with accent selected indicator.
			if viewBtn, ok := tester.AccessNamed("View options"); !ok || viewBtn.Selected {
				t.Fatalf("[%s] initial View options = %+v (ok=%v), want unselected", mode, viewBtn, ok)
			}
			v6Click(t, tester, "View options")
			v6Click(t, tester, "Sort by Activity")
			if sortMode != config.RepoSortActive {
				t.Fatalf("[%s] sortMode = %q, want %q", mode, sortMode, config.RepoSortActive)
			}
			if viewBtn, ok := tester.AccessNamed("View options"); !ok || !viewBtn.Selected {
				t.Fatalf("[%s] active sort View options = %+v (ok=%v), want selected indicator", mode, viewBtn, ok)
			}
			v6Click(t, tester, "View options")
			v6Click(t, tester, "Sort by Group")
			if sortMode != config.RepoSortGroup {
				t.Fatalf("[%s] sortMode = %q, want %q", mode, sortMode, config.RepoSortGroup)
			}

			// Collapse All -> Expand All via View options popover.
			v6Click(t, tester, "View options")
			v6Click(t, tester, "Collapse All")
			if !collapsedAll {
				t.Fatalf("[%s] CollapseAllSidebar did not fire", mode)
			}
			v6Click(t, tester, "View options")
			v6Click(t, tester, "Expand All")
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

func TestSidebarRemoteSelectionUsesUplinkBlue(t *testing.T) {
	localRepo := model.RepoSummary{Name: "alpha", Path: "/work/alpha", Group: "core", Branch: "main"}
	remoteRepo := model.RepoSummary{Name: "beta", Path: `C:\work\beta`, Group: "other", Branch: "dev"}
	hosts := []HostSection{
		{
			Meta:      app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
			Status:    app.HostOnline,
			Groups:    []GroupSection{{Name: "core", Repos: []model.RepoSummary{localRepo}}},
			RepoCount: 1,
		},
		{
			Meta:      app.HostMeta{ID: "win-ws", Name: "Windows Box", Kind: app.HostKindPeer, OS: "windows"},
			Status:    app.HostOnline,
			Groups:    []GroupSection{{Name: "other", Repos: []model.RepoSummary{remoteRepo}}},
			RepoCount: 1,
		},
	}

	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			p := theme.ForAppearance(dark)
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.Hosts = hosts
			vm.SelectedHostID = "win-ws"
			vm.SelectedRepoPath = remoteRepo.Path
			vm.SelectedWorktreePath = remoteRepo.Path
			vm.SelectedRepo = &remoteRepo

			snapshot := ui.NewSignal(&vm)
			tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, NewSplitState()) }, 1440, 840)

			// Focus sidebar list so active selection rail renders.
			v6Click(t, tester, "Repository beta")
			betaBtn, ok := tester.AccessNamed("Repository beta")
			if !ok {
				t.Fatalf("[%s] missing Repository beta", mode)
			}
			rowRect := ui.Rect{X: 0, Y: betaBtn.Bounds.Y, W: betaBtn.Bounds.X + betaBtn.Bounds.W, H: betaBtn.Bounds.H}
			if !hasPixelColor(tester, rowRect, p.HostRemote) {
				t.Fatalf("[%s] selected remote repo row did not render HostRemote rail/icon %v", mode, p.HostRemote)
			}

			// Switch to local repo and confirm Pine Teal selection accent.
			localVM := vm
			localVM.SelectedHostID = app.LocalHostID
			localVM.SelectedRepoPath = localRepo.Path
			localVM.SelectedWorktreePath = localRepo.Path
			localVM.SelectedRepo = &localRepo
			localVM.SidebarRevision++
			snapshot.Set(&localVM)
			tester.Frame()

			v6Click(t, tester, "Repository alpha")
			alphaBtn, ok := tester.AccessNamed("Repository alpha")
			if !ok {
				t.Fatalf("[%s] missing Repository alpha", mode)
			}
			localRect := ui.Rect{X: 0, Y: alphaBtn.Bounds.Y, W: alphaBtn.Bounds.X + alphaBtn.Bounds.W, H: alphaBtn.Bounds.H}
			if !hasPixelColor(tester, localRect, p.Accent) {
				t.Fatalf("[%s] selected local repo row did not render Pine Teal Accent %v", mode, p.Accent)
			}
		})
	}
}
