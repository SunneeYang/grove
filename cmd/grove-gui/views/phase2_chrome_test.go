package views

import (
	"slices"
	"strings"
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	"github.com/egoist/mygo/ui"
)

func TestPhase2PullSplitChevronDisabledDuringOperation(t *testing.T) {
	vm := sampleViewModel()
	vm.Branches = []model.BranchInfo{{Name: "feat/wt-cache", IsCurrent: true, Behind: 2}}
	snapshot := ui.NewSignal(&vm)
	var pulled []model.PullStrategy
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			PullSelected: func(strategy model.PullStrategy) { pulled = append(pulled, strategy) },
		}, NewSplitState())
	}, 1280, 800)

	p := theme.ForAppearance(vm.DarkMode)
	pullBtn, ok := tester.AccessNamed("Pull ↓2")
	if !ok || pullBtn.Disabled || pullBtn.Bounds.H != p.ToolbarHeight-8 {
		t.Fatalf("Pull button = %+v (ok=%v), want enabled height %.1f", pullBtn, ok, p.ToolbarHeight-8)
	}
	chev, ok := tester.AccessNamed("Pull options")
	if !ok || chev.Disabled || chev.Bounds.H != p.ToolbarHeight-8 {
		t.Fatalf("Pull options chevron = %+v (ok=%v), want enabled height %.1f", chev, ok, p.ToolbarHeight-8)
	}
	if chev.Bounds.X < pullBtn.Bounds.X+pullBtn.Bounds.W {
		t.Fatalf("Pull options overlaps Pull: pull=%+v chev=%+v", pullBtn.Bounds, chev.Bounds)
	}

	// Active conflict/operation must disable both Pull and Pull options chevron.
	blocked := vm
	blocked.OperationState = model.RepoOperationState{Kind: model.OpMerge, InProgress: true}
	snapshot.Set(&blocked)
	tester.Frame()

	if btn, ok := tester.AccessNamed("Pull ↓2"); !ok || !btn.Disabled {
		t.Fatalf("Pull during operation = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessNamed("Pull options"); !ok || !btn.Disabled {
		t.Fatalf("Pull options during operation = %+v (ok=%v), want disabled", btn, ok)
	}
	if len(pulled) != 0 {
		t.Fatalf("unexpected pull calls: %v", pulled)
	}
}

func TestPhase2StatusCapsuleFocusesWorkspaceAndHealthAlertIndependent(t *testing.T) {
	vm := sampleViewModel()
	repo := *vm.SelectedRepo
	repo.HealthStatus = model.HealthWarn
	vm.SelectedRepo = &repo
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()
	splits.Col1Visible.Set(false)

	var healthClicks int
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			OpenHealthModal: func() { healthClicks++ },
		}, splits)
	}, 1440, 840)

	shortcutDisplay := ResolveShortcutsFor(&vm).Display(CmdCommandPalette)
	if shortcutDisplay != "" && !tester.HasExactText(shortcutDisplay) {
		t.Errorf("wide window capsule missing shortcut badge %q", shortcutDisplay)
	}
	if info, ok := tester.AccessNamed("Switch repository"); !ok || !strings.Contains(info.Description, " — click or press "+shortcutDisplay+" for Command Palette") {
		t.Errorf("capsule tooltip = %q (ok=%v), want Command Palette hint", info.Description, ok)
	}

	// Clicking health alert must trigger OpenHealthModal without opening Command Palette or workspace tree.
	v6Click(t, tester, "Repository health warning")
	if healthClicks != 1 {
		t.Fatalf("health alert clicks = %d, want 1", healthClicks)
	}
	if splits.Col1Visible.Peek() || splits.commandPalette.Open.Peek() {
		t.Fatal("health alert click unexpectedly opened workspace tree or Command Palette")
	}

	// Clicking the interactive status capsule opens the Command Palette.
	v6Click(t, tester, "Switch repository")
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("status capsule click did not open Command Palette")
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Command Palette"); !ok {
		t.Fatal("Command Palette dialog not mounted after status capsule click")
	}
	if healthClicks != 1 {
		t.Fatalf("status capsule click triggered health alert: clicks=%d", healthClicks)
	}

	// Dismissing with Escape and clicking capsule again re-opens the Command Palette.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("Escape did not close Command Palette")
	}
	v6Click(t, tester, "Switch repository")
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("second status capsule click did not re-open Command Palette")
	}

	// Narrow window hides the trailing shortcut badge to keep capsule compact.
	narrow := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{}, NewSplitState())
	}, 960, 600)
	if shortcutDisplay != "" && narrow.HasExactText(shortcutDisplay) {
		t.Errorf("narrow window capsule should hide shortcut badge %q", shortcutDisplay)
	}
}

func TestPhase2CommitDockContextCounterAndSplitMenu(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	vm.CommitSubject = "feat: split commit button"
	snapshot := ui.NewSignal(&vm)
	var commits, commitAndPushes int
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			Commit:        func() { commits++ },
			CommitAndPush: func() { commitAndPushes++ },
		}, NewSplitState())
	}, 1280, 800)

	p := theme.ForAppearance(vm.DarkMode)

	// Target branch and staged count badge are visible in the commit dock context strip.
	if !tester.HasExactText("1 staged") {
		t.Fatal("commit dock missing '1 staged' badge")
	}
	subjectBox, ok := tester.Find("Commit subject")
	if !ok {
		t.Fatal("missing Commit subject input")
	}
	stagedBadge, ok := tester.Find("1 staged")
	if !ok || stagedBadge.Y >= subjectBox.Y {
		t.Fatalf("staged badge = %+v should appear above Commit subject %+v", stagedBadge, subjectBox)
	}
	if !tester.HasExactText("feat/wt-cache") {
		t.Fatal("commit dock missing target branch name")
	}

	// Primary Commit and Commit options chevron share exact height p.SearchHeight.
	commitBtn, ok := tester.AccessByRole(ui.RoleButton, "Commit")
	if !ok || commitBtn.Disabled || commitBtn.Bounds.H != p.SearchHeight {
		t.Fatalf("Commit button = %+v (ok=%v), want enabled height %.1f", commitBtn, ok, p.SearchHeight)
	}
	optsBtn, ok := tester.AccessNamed("Commit options")
	if !ok || optsBtn.Disabled || optsBtn.Bounds.H != p.SearchHeight {
		t.Fatalf("Commit options button = %+v (ok=%v), want enabled height %.1f", optsBtn, ok, p.SearchHeight)
	}

	// Opening Commit options menu and choosing Commit & Push triggers CommitAndPush.
	v6Click(t, tester, "Commit options")
	if !slices.Contains(tester.Menu(), "Commit & Push") {
		t.Fatalf("Commit options menu missing 'Commit & Push' (menu=%v)", tester.Menu())
	}
	v6ChooseMenu(t, tester, "Commit & Push")
	if commitAndPushes != 1 || commits != 0 {
		t.Fatalf("after Commit & Push: commits=%d commitAndPushes=%d, want 0/1", commits, commitAndPushes)
	}

	// Subject length > 72 renders danger counter; detached + 0 staged shows Detached HEAD + No staged files.
	detached := vm
	wt := *vm.SelectedWorktree
	wt.Branch = ""
	wt.IsDetached = true
	detached.SelectedWorktree = &wt
	detached.Changes = []model.FileChange{{Path: "README.md", Status: "M", Staged: false}}
	detached.CommitSubject = strings.Repeat("a", 75)
	detached.InputEdits.CommitSubject++
	snapshot.Set(&detached)
	tester.Frame()

	if !tester.HasExactText("Detached HEAD") {
		t.Fatal("detached worktree missing 'Detached HEAD' badge in commit dock")
	}
	if !tester.HasExactText("No staged files") {
		t.Fatal("zero staged files missing 'No staged files' indicator in commit dock")
	}
	counterBox, ok := tester.Find("75")
	if !ok {
		t.Fatal("subject length counter '75' missing")
	}
	if !hasPixelColor(tester, counterBox, p.Danger) {
		t.Errorf("subject counter '75' did not render in danger color %v", p.Danger)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Commit"); !ok || !btn.Disabled {
		t.Fatalf("Commit with no staged files = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessNamed("Commit options"); !ok || !btn.Disabled {
		t.Fatalf("Commit options with no staged files = %+v (ok=%v), want disabled", btn, ok)
	}
}

func TestPhase2StageAllUnstageAllAndSettingsToggle(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	var stages, unstages, wsToggles int
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			StageAll:               func() { stages++ },
			UnstageAll:             func() { unstages++ },
			ToggleIgnoreWhitespace: func() { wsToggles++ },
		}, splits)
	}, 1280, 800)

	v6Click(t, tester, "Stage All")
	v6Click(t, tester, "Unstage All")
	if stages != 1 || unstages != 1 {
		t.Fatalf("bulk buttons fired: stage=%d unstage=%d, want 1/1", stages, unstages)
	}

	// Verify filtered tooltip text updates when FileFilter is active.
	filtered := vm
	filtered.FileFilter = "parser"
	filtered.InputEdits.FileFilter++
	snapshot.Set(&filtered)
	tester.Frame()
	if !tester.HasExactText("1/3") {
		t.Fatalf("expected file filter count '1/3', texts=%v", tester.Texts())
	}

	// Open Settings Tools & Diff tab and toggle Ignore Whitespace.
	splits.openSettings(SettingsToolsDiff, Actions{})
	tester.Frame()
	toggle, ok := tester.AccessByRole(ui.RoleButton, "Ignore Whitespace")
	if !ok || toggle.Disabled {
		t.Fatalf("Ignore Whitespace toggle = %+v (ok=%v), want enabled", toggle, ok)
	}
	if slices.Contains(tester.Texts(), "Ignore Whitespace") {
		v6Click(t, tester, "Ignore Whitespace")
	}
	if wsToggles != 1 {
		t.Fatalf("Ignore Whitespace toggles = %d, want 1", wsToggles)
	}
}

func TestPhase3RemoteContextGuardrailToolbarAndNavigator(t *testing.T) {
	localRepo := model.RepoSummary{Name: "grove", Path: "/work/grove", Group: "core", Branch: "main"}
	peerRepo := model.RepoSummary{Name: "grove", Path: `C:\work\grove`, Group: "other", Branch: "win-feat"}
	sshRepo := model.RepoSummary{Name: "grove", Path: "/srv/grove", Group: "other", Branch: "linux-rel"}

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
			Groups:    []GroupSection{{Name: "other", Repos: []model.RepoSummary{peerRepo}}},
			RepoCount: 1,
		},
		{
			Meta:      app.HostMeta{ID: "linux-01", Name: "Build 01", Kind: app.HostKindSSH, OS: "linux"},
			Status:    app.HostOnline,
			Groups:    []GroupSection{{Name: "other", Repos: []model.RepoSummary{sshRepo}}},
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
			vm.SelectedHostID = app.LocalHostID
			vm.SelectedRepoPath = localRepo.Path
			vm.SelectedWorktreePath = localRepo.Path
			vm.SelectedRepo = &localRepo
			vm.SelectedWorktree = &model.WorktreeInfo{Path: localRepo.Path, Branch: localRepo.Branch, IsMain: true}
			vm.LFSStatus = model.LFSStatus{Enabled: true, PointerCount: 2}

			snapshot := ui.NewSignal(&vm)
			splits := NewSplitState()
			var copiedPath string
			var openedTool workspace.ExternalTool
			act := Actions{
				CopyRemotePath: func(path string) { copiedPath = path },
				OpenExternal:   func(tool workspace.ExternalTool) { openedTool = tool },
			}
			tester := ui.NewTester(func() { LiveRoot(snapshot, act, splits) }, 1440, 840)

			// Local selection: no remote guardrail bar, Open In dropdown, no remote host badge in Col 2.
			if _, ok := tester.AccessNamed("Remote host context"); ok {
				t.Fatalf("[%s] local selection must not render 2px remote guardrail bar", mode)
			}
			if _, ok := tester.AccessNamed("Open In"); !ok {
				t.Fatalf("[%s] local selection missing Open In dropdown", mode)
			}
			if _, ok := tester.AccessNamed("Remote host Windows Box"); ok {
				t.Fatalf("[%s] local selection must not show remote host badge in Col 2", mode)
			}

			// Switch to Peer remote host: 2px Uplink Blue guardrail, blue capsule/Col 2 badge, direct 1-click Copy Path.
			peerVM := vm
			peerVM.SelectedHostID = "win-ws"
			peerVM.SelectedRepoPath = peerRepo.Path
			peerVM.SelectedWorktreePath = peerRepo.Path
			peerVM.SelectedRepo = &peerRepo
			peerVM.SelectedWorktree = &model.WorktreeInfo{Path: peerRepo.Path, Branch: peerRepo.Branch, IsMain: true}
			peerVM.SidebarRevision++
			snapshot.Set(&peerVM)
			tester.Frame()

			bar, ok := tester.AccessNamed("Remote host context")
			if !ok || bar.Bounds.Y != 0 || bar.Bounds.H != 2 || bar.Bounds.W < 1439 {
				t.Fatalf("[%s] remote guardrail bar = %+v (ok=%v), want 2px full-width at Y=0", mode, bar, ok)
			}
			if !hasPixelColor(tester, bar.Bounds, p.HostRemote) {
				t.Fatalf("[%s] remote guardrail bar did not render in HostRemote %v", mode, p.HostRemote)
			}

			// Peer host renders direct 1-click Copy Path button (no Open In / Remote SSH dropdown).
			if _, ok := tester.AccessNamed("Open In"); ok {
				t.Fatalf("[%s] peer host should not render Open In button", mode)
			}
			if _, ok := tester.AccessNamed("Remote SSH"); ok {
				t.Fatalf("[%s] peer host should not render Remote SSH button", mode)
			}
			v6Click(t, tester, "Copy Path")
			if copiedPath != peerRepo.Path {
				t.Fatalf("[%s] direct Copy Path got %q, want %q", mode, copiedPath, peerRepo.Path)
			}

			// Col 2 Repo Navigator shows remote host indicator even when Col 1 is collapsed and Col 2 is narrow (200px) with LFS.
			splits.Col1Visible.Set(false)
			splits.RepoNavWidth.Set(200)
			tester.Frame()

			col2Host, ok := tester.AccessNamed("Remote host Windows Box")
			if !ok || col2Host.Bounds.W == 0 {
				t.Fatalf("[%s] Col 2 missing Remote host Windows Box indicator when Col 1 collapsed", mode)
			}
			if !hasPixelColor(tester, col2Host.Bounds, p.HostRemote) {
				t.Fatalf("[%s] Col 2 remote host indicator did not render in HostRemote %v", mode, p.HostRemote)
			}
			lfsBtn, ok := tester.AccessNamed("LFS")
			if !ok || lfsBtn.Bounds.X+lfsBtn.Bounds.W > 200.5 {
				t.Fatalf("[%s] LFS pill clipped at 200px Col 2 width: %+v", mode, lfsBtn.Bounds)
			}
			flowBtn, ok := tester.AccessNamed("Flow ▾")
			if !ok || flowBtn.Bounds.X+flowBtn.Bounds.W > 200.5 || flowBtn.Bounds.X < lfsBtn.Bounds.X+lfsBtn.Bounds.W-0.5 {
				t.Fatalf("[%s] Flow pill clipped or overlapped at 200px Col 2 width: flow=%+v lfs=%+v", mode, flowBtn.Bounds, lfsBtn.Bounds)
			}

			// Switch to SSH remote host: Remote SSH dropdown with Terminal (SSH) & Copy Remote Path.
			sshVM := peerVM
			sshVM.SelectedHostID = "linux-01"
			sshVM.SelectedRepoPath = sshRepo.Path
			sshVM.SelectedWorktreePath = sshRepo.Path
			sshVM.SelectedRepo = &sshRepo
			sshVM.SelectedWorktree = &model.WorktreeInfo{Path: sshRepo.Path, Branch: sshRepo.Branch, IsMain: true}
			sshVM.SidebarRevision++
			snapshot.Set(&sshVM)
			tester.Frame()

			if _, ok := tester.AccessNamed("Copy Path"); ok {
				t.Fatalf("[%s] SSH host should render Remote SSH dropdown, not direct Copy Path", mode)
			}
			v6Click(t, tester, "Remote SSH")
			if menu := tester.Menu(); !slices.Contains(menu, "Terminal (SSH)") || !slices.Contains(menu, "Copy Remote Path") {
				t.Fatalf("[%s] Remote SSH menu missing expected items: %v", mode, menu)
			}
			v6ChooseMenu(t, tester, "Terminal (SSH)")
			if openedTool != workspace.ToolTerminal {
				t.Fatalf("[%s] Remote SSH Terminal action got %q, want %q", mode, openedTool, workspace.ToolTerminal)
			}

			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads: %v", mode, untracked)
			}
		})
	}
}

func TestPhase3RemoteQuickPopover(t *testing.T) {
	// Single-host with sharing off must NOT mount Remote status pill.
	singleVM := sampleViewModel()
	singleVM.Hosts = []HostSection{{
		Meta:   app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
		Status: app.HostOnline,
		Groups: singleVM.Groups,
	}}
	singleVM.RemoteServer.Running = false
	singleVM.RemoteServer.ActiveClientCount = 0
	singleTester := ui.NewTester(func() { Root(singleVM, Actions{}) }, 1360, 860)
	if _, ok := singleTester.AccessNamed("Remote status"); ok {
		t.Fatal("single-host with sharing off should not render Remote status pill")
	}

	// Multi-host with 0 inbound clients and sharing off MUST render Remote status pill with online/total count.
	vm := sampleViewModel()
	vm.Hosts = []HostSection{
		{
			Meta:      app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
			Status:    app.HostOnline,
			RepoCount: 2,
		},
		{
			Meta:      app.HostMeta{ID: "win-ws", Name: "Windows Box", Kind: app.HostKindPeer, OS: "windows"},
			Status:    app.HostOnline,
			RepoCount: 3,
		},
		{
			Meta:   app.HostMeta{ID: "linux-01", Name: "Build 01", Kind: app.HostKindSSH, OS: "linux"},
			Status: app.HostOffline,
		},
	}
	vm.RemoteServer.Running = false
	vm.RemoteServer.ActiveClientCount = 0

	snapshot := ui.NewSignal(&vm)
	var focusedHost, reconnectedHost string
	var toggledSharing []bool
	var addOpened bool
	var openedTab SettingsTab
	act := Actions{
		SetHostScope:       func(id string) { focusedHost = id },
		ReconnectHost:      func(id string) { reconnectedHost = id },
		ToggleRemoteServer: func(on bool) { toggledSharing = append(toggledSharing, on) },
		OpenAddComputer:    func(AddComputerMode) { addOpened = true },
		OpenSettings:       func(tab SettingsTab) { openedTab = tab },
	}
	tester := ui.NewTester(func() { LiveRoot(snapshot, act, NewSplitState()) }, 1440, 840)

	pill, ok := tester.AccessNamed("Remote status")
	if !ok {
		t.Fatal("multi-host should render Remote status quick popover pill")
	}
	if !tester.HasExactText("1/2") {
		t.Fatalf("expected 1/2 online remote count, texts=%v", tester.Texts())
	}
	p := theme.ForAppearance(vm.DarkMode)
	if !hasPixelColor(tester, pill.Bounds, p.HealthWarn) {
		t.Fatalf("offline host should render amber warning dot %v on Remote status pill", p.HealthWarn)
	}

	// Clicking online host focuses it.
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "Windows Box")
	if focusedHost != "win-ws" {
		t.Fatalf("focusedHost = %q, want win-ws", focusedHost)
	}

	// Clicking offline host reconnects it.
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "Build 01")
	if reconnectedHost != "linux-01" {
		t.Fatalf("reconnectedHost = %q, want linux-01", reconnectedHost)
	}

	// Start Remote Sharing toggle fires ToggleRemoteServer(true).
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "Start Remote Sharing")
	if len(toggledSharing) != 1 || !toggledSharing[0] {
		t.Fatalf("toggledSharing = %v, want [true]", toggledSharing)
	}

	// When sharing is running and all hosts online, Stop Remote Sharing fires ToggleRemoteServer(false) and dot turns green.
	onlineVM := vm
	onlineVM.Hosts = slices.Clone(vm.Hosts)
	onlineVM.Hosts[2].Status = app.HostOnline
	onlineVM.RemoteServer.Running = true
	snapshot.Set(&onlineVM)
	tester.Frame()

	pill, _ = tester.AccessNamed("Remote status")
	if !hasPixelColor(tester, pill.Bounds, p.HealthOK) {
		t.Fatalf("all online remote hosts should render green status dot %v", p.HealthOK)
	}
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "Stop Remote Sharing")
	if len(toggledSharing) != 2 || toggledSharing[1] {
		t.Fatalf("toggledSharing = %v, want [true false]", toggledSharing)
	}

	// + Add Computer… and Remote Settings… shortcuts work from the popover.
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "+ Add Computer…")
	if !addOpened {
		t.Fatal("+ Add Computer… did not invoke OpenAddComputer")
	}
	v6Click(t, tester, "Remote status")
	v6ChooseMenu(t, tester, "Remote Settings…")
	if openedTab != SettingsRemote {
		t.Fatalf("openedTab = %v, want SettingsRemote", openedTab)
	}
}
