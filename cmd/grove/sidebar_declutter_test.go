package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
	remoteruntime "grove/internal/remote/runtime"
)

func TestSidebarDeclutterVisibilityPinSortHideAndPersistence(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	m.width, m.height = 120, 34

	// Single-host mode must never render Host Scope badge and '@' must stay a no-op.
	if plain := ansi.Strip(m.View()); strings.Contains(plain, "[@") {
		t.Fatalf("single-host mode unexpectedly rendered host scope badge:\n%s", plain)
	}
	m.focus = paneWorkspaces
	keys(t, m, "@")
	if m.dialog != nil || m.hostScope != "" {
		t.Fatalf("single-host '@' unexpectedly opened picker or changed scope: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}

	// Converged worktree rows: single-worktree repo does not expand on Space.
	dirtyIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.dirty && !r.pinned })
	if dirtyIdx < 0 {
		t.Fatalf("dirty repo row not found: %+v", m.rows)
	}
	m.focus = paneWorkspaces
	m.selected = dirtyIdx
	beforeRows := len(m.rows)
	keys(t, m, "space")
	if len(m.rows) != beforeRows {
		t.Fatalf("single-worktree repo expanded unexpectedly: before=%d after=%d", beforeRows, len(m.rows))
	}

	// Create a linked worktree and verify converged worktree rendering across 80x24..160x48 and themes.
	if _, err := w.svc.Worktree.Create(t.Context(), w.dirty, worktree.CreateOptions{Branch: "feature/compact", NewBranch: true}); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	dirtyIdx = slices.IndexFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.dirty && !r.pinned })
	m.focus = paneWorkspaces
	m.selected = dirtyIdx
	keys(t, m, "space")
	if !slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.tree != nil && r.repoPath() == w.dirty }) {
		t.Fatal("multi-worktree repo did not expand")
	}
	for _, profile := range []string{"dark", "light", "no-color"} {
		setRenderProfile(t, profile)
		m.styles = NewStyles()
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {140, 40}, {160, 48}} {
			m.width, m.height = sz[0], sz[1]
			view := m.View()
			assertViewSize(t, view, sz[0], sz[1])
			if profile == "no-color" && strings.Contains(view, "\x1b[") {
				t.Fatalf("NO_COLOR emitted ANSI escapes at %dx%d", sz[0], sz[1])
			}
		}
	}
	m.width, m.height = 120, 34

	// 1. Pin dirty repo with '*' and verify Pinned section + atomic config.toml persistence.
	dirtyIdx = slices.IndexFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.dirty && !r.pinned })
	m.selected = dirtyIdx
	keys(t, m, "*")
	if !m.rows[0].isPinnedHeader() || m.rows[0].count != 1 {
		t.Fatalf("expected Pinned (1) header at top, got %+v", m.rows[0])
	}
	if !m.rows[1].pinned || m.rows[1].repoPath() != w.dirty {
		t.Fatalf("expected dirty repo pinned at row 1, got %+v", m.rows[1])
	}
	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("config.Load after pin: %v", err)
	}
	if !groveapp.RepoPinned(groveapp.LocalHostID, w.dirty, reloaded) {
		t.Fatalf("pinned repo not persisted to config.toml: %+v", reloaded.Groups.PinnedRepos)
	}

	// 2. Toggle Activity Sort with 's' and verify persistence & ordering (dirty group before clean group).
	m.cfg.Groups.Order = []string{"beta", "alpha"}
	m.svc.Workspace.SetGroupOrder(m.cfg.Groups.Order)
	keys(t, m, "ctrl+r")
	// In group mode, beta (clean-repo) comes before alpha (dirty-repo).
	firstGroup := func() string {
		for _, r := range m.rows {
			if r.isGroup() {
				return r.group
			}
		}
		return ""
	}
	if got := firstGroup(); got != "beta" {
		t.Fatalf("group sort first group = %q, want beta", got)
	}
	keys(t, m, "s")
	if m.repoSortMode() != config.RepoSortActive {
		t.Fatalf("sort mode = %q, want active", m.repoSortMode())
	}
	if got := firstGroup(); got != "alpha" {
		t.Fatalf("activity sort first group = %q, want alpha (dirty repo)", got)
	}
	assertContains(t, ansi.Strip(m.View()), "[Active]")
	reloaded, err = config.Load(w.configPath)
	if err != nil || reloaded.UI.RepoSort != config.RepoSortActive {
		t.Fatalf("repo_sort not persisted: %+v err=%v", reloaded, err)
	}

	// 3. Collapse All ('-') and Expand All ('+') persist collapsed_groups and hydrate on fresh app.
	keys(t, m, "-")
	if !m.folded["alpha"] || !m.folded["beta"] {
		t.Fatalf("collapse all did not fold groups: %+v", m.folded)
	}
	if len(m.expanded) != 0 {
		t.Fatalf("collapse all did not collapse expanded worktrees: %+v", m.expanded)
	}
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(reloaded.Groups.CollapsedGroups, "alpha") || !slices.Contains(reloaded.Groups.CollapsedGroups, "beta") {
		t.Fatalf("collapsed_groups not persisted: %v", reloaded.Groups.CollapsedGroups)
	}
	hydrated := newApp(t.Context(), reloaded, w.svc, eventbus.New(), "")
	t.Cleanup(func() { hydrated.stopAllRemote() })
	if !hydrated.folded["alpha"] || !hydrated.folded["beta"] {
		t.Fatalf("newApp did not hydrate collapsed_groups: %+v", hydrated.folded)
	}
	keys(t, m, "+")
	if m.folded["alpha"] || m.folded["beta"] {
		t.Fatalf("expand all did not unfold groups: %+v", m.folded)
	}

	// 4. Hide repo ('x') excludes it from rows, counts, Command Palette, and Batch Actions, and adds Hidden (1) drawer.
	cleanIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.clean && !r.pinned })
	if cleanIdx < 0 {
		t.Fatal("clean repo row not found")
	}
	m.selected = cleanIdx
	keys(t, m, "x")
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.clean }) {
		t.Fatal("hidden repo still appears in workspace rows")
	}
	for _, a := range m.paletteTargets() {
		if a.target == w.clean {
			t.Fatalf("hidden repo leaked into Command Palette: %+v", a)
		}
	}
	// Batch actions must also exclude hidden repo.
	keys(t, m, "B")
	if m.dialog == nil || m.dialog.kind != "batch" {
		t.Fatalf("expected batch dialog, got %+v", m.dialog)
	}
	if slices.Contains(m.dialog.paths, w.clean) {
		t.Fatalf("hidden repo leaked into batch paths: %v", m.dialog.paths)
	}
	keys(t, m, "esc")

	// Hidden (1) drawer appears collapsed at bottom, expands on Enter, and unhides on Enter.
	hiddenHdrIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.isHiddenHeader() })
	if hiddenHdrIdx < 0 || m.rows[hiddenHdrIdx].count != 1 {
		t.Fatalf("expected Hidden (1) drawer header, got rows=%+v", m.rows)
	}
	assertContains(t, ansi.Strip(m.View()), "Hidden (1)")
	m.selected = hiddenHdrIdx
	keys(t, m, "enter")
	if !m.hiddenDrawerOpen {
		t.Fatal("Enter on Hidden header did not expand drawer")
	}
	hiddenItemIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.isHiddenItem() })
	if hiddenItemIdx < 0 {
		t.Fatal("expanded hidden drawer missing item row")
	}
	// Verify saving an unrelated Settings tab (Appearance -> dark) preserves pinned_repos, hidden_repos, repo_sort!
	drain(t, m, m.openSettings(settingsAppearance))
	keys(t, m, "enter") // cycles appearance
	drain(t, m, special(m, tea.KeyCtrlS))
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !groveapp.RepoPinned(groveapp.LocalHostID, w.dirty, reloaded) ||
		!slices.Contains(reloaded.Groups.HiddenRepos, w.clean) ||
		reloaded.UI.RepoSort != config.RepoSortActive {
		t.Fatalf("saving unrelated Settings tab clobbered sidebar fields: %+v", reloaded)
	}

	// Verify Settings -> Hosts & Roots exposes Hidden dirs field.
	drain(t, m, m.openSettings(settingsHosts))
	wsFields := m.settingsFields(m.dialog.settings)
	if !slices.ContainsFunc(wsFields, func(f settingField) bool { return f.label == "Hidden dirs" }) {
		t.Fatalf("Settings -> Hosts & Roots missing Hidden dirs field: %+v", wsFields)
	}
	keys(t, m, "esc")

	// Unhide clean repo via Enter on hidden item row.
	m.focus = paneWorkspaces
	hiddenItemIdx = slices.IndexFunc(m.rows, func(r repoRow) bool { return r.isHiddenItem() })
	m.selected = hiddenItemIdx
	keys(t, m, "enter")
	if !slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.clean }) {
		t.Fatalf("unhiding clean repo did not restore it to workspace rows: %+v", m.rows)
	}

	// Hide entire group 'beta' ('x' on group row) -> persists to hidden_dirs!
	betaHdrIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.isGroup() && r.group == "beta" })
	if betaHdrIdx < 0 {
		t.Fatal("beta group header not found")
	}
	m.selected = betaHdrIdx
	keys(t, m, "x")
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.repoPath() == w.clean }) {
		t.Fatal("hiding group beta did not hide clean-repo")
	}
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(reloaded.Groups.HiddenDirs, "beta") {
		t.Fatalf("hidden group not persisted to hidden_dirs: %v", reloaded.Groups.HiddenDirs)
	}
}

func TestSidebarDeclutterMultiHostScopePinHiddenAndBatch(t *testing.T) {
	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "declutter-multi-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	m.width, m.height = 140, 40

	sharedPath := "/work/shared-app"
	localShared := model.RepoSummary{Name: "shared-app", Path: sharedPath, Group: "alpha", Branch: "local-main", StagedCount: 1}
	winShared := model.RepoSummary{Name: "shared-app", Path: sharedPath, Group: "alpha", Branch: "win-main", UnstagedCount: 2}
	winExtra := model.RepoSummary{Name: "win-tool", Path: `D:\work\win-tool`, Group: "tools", Branch: "dev"}

	m.cfg.Hosts = []config.HostConfig{
		{ID: "win-dev", Name: "Win Dev", Kind: config.HostKindPeer, Enabled: false, Address: "100.64.0.12:29418"},
		{ID: "offline-box", Name: "Offline Box", Kind: config.HostKindSSH, Enabled: false, SSHTarget: "dev@off"},
	}
	m.remoteMgr.SyncConfig(m.cfg)
	m.cfg.Hosts[0].Enabled = true
	m.cfg.Hosts[1].Enabled = true
	m.setHostRepos(groveapp.LocalHostID, append([]model.RepoSummary{localShared}, m.repos...))
	localSnap, _ := m.remoteMgr.Snapshot(groveapp.LocalHostID)
	m.Update(remoteHostsChangedMsg{
		snapshots: []remoteruntime.HostSnapshot{
			localSnap,
			{
				Meta:   groveapp.HostMeta{ID: "win-dev", Name: "Win Dev", Kind: groveapp.HostKindPeer, OS: "windows", PathSep: `\`},
				Config: m.cfg.Hosts[0],
				Status: groveapp.HostOnline,
				Repos:  []model.RepoSummary{winShared, winExtra},
			},
			{
				Meta:   groveapp.HostMeta{ID: "offline-box", Name: "Offline Box", Kind: groveapp.HostKindSSH, PathSep: "/"},
				Config: m.cfg.Hosts[1],
				Status: groveapp.HostOffline,
			},
		},
	})
	m.focus = paneWorkspaces
	assertContains(t, ansi.Strip(m.View()), "[@All · 3h]")

	// Pin win-dev:/work/shared-app only; local:/work/shared-app must NOT be pinned.
	winSharedIdx := slices.IndexFunc(m.rows, func(r repoRow) bool {
		return r.effectiveHostID() == "win-dev" && r.repoPath() == sharedPath && !r.pinned
	})
	if winSharedIdx < 0 {
		t.Fatal("win-dev shared-app row not found")
	}
	m.selected = winSharedIdx
	keys(t, m, "*")
	if !groveapp.RepoPinned("win-dev", sharedPath, m.cfg) || groveapp.RepoPinned(groveapp.LocalHostID, sharedPath, m.cfg) {
		t.Fatal("pin isolation failed between win-dev and local for identical path")
	}

	// Hide win-dev:/work/shared-app -> local:/work/shared-app must remain visible!
	winSharedIdx = slices.IndexFunc(m.rows, func(r repoRow) bool {
		return r.effectiveHostID() == "win-dev" && r.repoPath() == sharedPath && !r.pinned
	})
	m.selected = winSharedIdx
	keys(t, m, "x")
	if !slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.effectiveHostID() == groveapp.LocalHostID && r.repoPath() == sharedPath }) {
		t.Fatal("hiding win-dev repo hid identical local repo")
	}
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.effectiveHostID() == "win-dev" && r.repoPath() == sharedPath }) {
		t.Fatal("hidden win-dev repo still visible")
	}

	// Pin win-tool on win-dev and local dirty-repo on local to verify Host Scope scoping.
	winToolIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.effectiveHostID() == "win-dev" && r.repoPath() == winExtra.Path })
	m.selected = winToolIdx
	keys(t, m, "*")
	localDirtyIdx := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.effectiveHostID() == groveapp.LocalHostID && r.repoPath() == w.dirty && !r.pinned })
	m.selected = localDirtyIdx
	keys(t, m, "*")

	// '@' opens Host Switcher Picker; Esc and q cancel without changing scope.
	keys(t, m, "@")
	if m.dialog == nil || m.dialog.kind != "host-scope" {
		t.Fatalf("expected host-scope picker dialog on @, got %+v", m.dialog)
	}
	pickerView := ansi.Strip(m.View())
	assertContains(t, pickerView, "Host Scope", "All Hosts", "(3 hosts)", "Win Dev", "Offline Box", "local", "peer", "ssh", "✓")
	keys(t, m, "esc")
	if m.dialog != nil || m.hostScope != "" {
		t.Fatalf("Esc did not cancel host-scope picker cleanly: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
	keys(t, m, "@", "j", "q")
	if m.dialog != nil || m.hostScope != "" {
		t.Fatalf("q did not cancel host-scope picker cleanly: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}

	// Open picker, move to local with 'j' and select with Enter.
	keys(t, m, "@", "j", "enter")
	if m.dialog != nil || m.hostScope != groveapp.LocalHostID {
		t.Fatalf("picker select local failed: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
	// Scoped to local: Pinned shows only local dirty-repo, Hidden drawer is empty (win-dev's hidden entry is out of scope).
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.effectiveHostID() == "win-dev" }) {
		t.Fatal("local scope leaked win-dev rows")
	}
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.isHiddenHeader() }) {
		t.Fatal("local scope leaked win-dev hidden drawer")
	}
	// Collapse All in local scope folds only local groups.
	keys(t, m, "-")
	if !m.folded["alpha"] {
		t.Fatal("collapse all in local scope did not fold local alpha")
	}
	if m.folded[groupFoldKey("win-dev", "tools")] {
		t.Fatal("collapse all in local scope folded win-dev group")
	}

	// Open picker (starts at active scope: local), move down to win-dev and select with Space.
	keys(t, m, "@", "j", "space")
	if m.dialog != nil || m.hostScope != "win-dev" {
		t.Fatalf("picker select win-dev failed: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
	if slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.isHost() }) {
		t.Fatal("single-host scope rendered redundant Host header row")
	}
	assertContains(t, ansi.Strip(m.View()), "[@Win Dev]", "Hidden (1)")
	// Batch dialog in win-dev scope includes only visible win-tool, NOT hidden shared-app or local repos!
	keys(t, m, "B")
	if m.dialog == nil || m.dialog.kind != "batch" || m.dialog.hostID != "win-dev" || !slices.Equal(m.dialog.paths, []string{winExtra.Path}) {
		t.Fatalf("scoped batch dialog mismatch: %+v", m.dialog)
	}
	keys(t, m, "esc")

	// Open picker, move down to offline-box (configured offline host stays selectable in picker).
	keys(t, m, "@", "j", "enter")
	if m.dialog != nil || m.hostScope != "offline-box" {
		t.Fatalf("picker select offline-box failed: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
	if !slices.ContainsFunc(m.rows, func(r repoRow) bool { return r.isHostStatus() && r.effectiveHostID() == "offline-box" }) {
		t.Fatalf("offline-box scope missing host status row: %+v", m.rows)
	}

	// Open picker and press '0' to immediately restore All Hosts.
	keys(t, m, "@", "0")
	if m.dialog != nil || m.hostScope != "" {
		t.Fatalf("'0' in host picker did not restore All Hosts: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}

	// Ctrl+K Command Palette "Scope: <host>" actions continue working identically.
	drain(t, m, special(m, tea.KeyCtrlK))
	if m.dialog == nil || m.dialog.kind != "palette" {
		t.Fatalf("expected palette dialog on Ctrl+K, got %+v", m.dialog)
	}
	m.dialog.query = "Scope: Win Dev"
	keys(t, m, "enter")
	if m.hostScope != "win-dev" {
		t.Fatalf("palette Scope: Win Dev failed, scope = %q", m.hostScope)
	}
	drain(t, m, special(m, tea.KeyCtrlK))
	m.dialog.query = "Scope: All Hosts"
	keys(t, m, "enter")
	if m.hostScope != "" {
		t.Fatalf("palette Scope: All Hosts failed, scope = %q", m.hostScope)
	}
}

func TestHostSwitcherPickerTwelveHostsViewportAndBadges(t *testing.T) {
	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "picker-12-hosts-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath

	// Build 12 hosts total: Local + 11 remote hosts across online/connecting/error/offline and peer/ssh.
	type remoteSpec struct {
		id     string
		name   string
		kind   string
		metaK  groveapp.HostKind
		status groveapp.HostStatus
		repos  int
		dirty  int
	}
	specs := []remoteSpec{
		{"win-workstation", "Win Workstation", config.HostKindPeer, groveapp.HostKindPeer, groveapp.HostOnline, 4, 2},
		{"linux-build-01", "Linux Build 01", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostConnecting, 0, 0},
		{"gpu-cluster-east", "GPU Cluster East", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostError, 0, 0},
		{"offline-archive", "Offline Archive", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostOffline, 0, 0},
		{"peer-studio-05", "Studio Mac 05", config.HostKindPeer, groveapp.HostKindPeer, groveapp.HostOnline, 3, 1},
		{"ssh-edge-06", "Edge Node 06", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostOnline, 2, 0},
		{"peer-lab-07", "Lab Rig 07", config.HostKindPeer, groveapp.HostKindPeer, groveapp.HostOnline, 1, 1},
		{"ssh-ci-08", "CI Runner 08", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostOnline, 5, 0},
		{"peer-qa-09", "QA Box 09", config.HostKindPeer, groveapp.HostKindPeer, groveapp.HostOnline, 2, 1},
		{"ssh-prod-10", "Prod Bastion 10", config.HostKindSSH, groveapp.HostKindSSH, groveapp.HostOnline, 1, 0},
		{"peer-render-11", "Render Farm Workstation 11", config.HostKindPeer, groveapp.HostKindPeer, groveapp.HostOnline, 3, 2},
	}

	localSnap, _ := m.remoteMgr.Snapshot(groveapp.LocalHostID)
	snaps := []remoteruntime.HostSnapshot{localSnap}
	for _, sp := range specs {
		hc := config.HostConfig{ID: sp.id, Name: sp.name, Kind: sp.kind, Enabled: false}
		if sp.kind == config.HostKindPeer {
			hc.Address = "100.64.0.10:29418"
		} else {
			hc.SSHTarget = "dev@" + sp.id
		}
		m.cfg.Hosts = append(m.cfg.Hosts, hc)
		var repos []model.RepoSummary
		for i := range sp.repos {
			r := model.RepoSummary{
				Name:   fmt.Sprintf("%s-repo-%d", sp.id, i+1),
				Path:   fmt.Sprintf("/srv/%s/repo-%d", sp.id, i+1),
				Group:  "work",
				Branch: "main",
			}
			if i < sp.dirty {
				r.UnstagedCount = 1
			}
			repos = append(repos, r)
		}
		snaps = append(snaps, remoteruntime.HostSnapshot{
			Meta:   groveapp.HostMeta{ID: sp.id, Name: sp.name, Kind: sp.metaK, PathSep: "/"},
			Config: hc,
			Status: sp.status,
			Repos:  repos,
		})
	}
	m.remoteMgr.SyncConfig(m.cfg)
	for i := range m.cfg.Hosts {
		m.cfg.Hosts[i].Enabled = true
	}
	for i := 1; i < len(snaps); i++ {
		snaps[i].Config.Enabled = true
	}
	m.Update(remoteHostsChangedMsg{snapshots: snaps})
	m.focus = paneWorkspaces

	sizes := [][2]int{{80, 24}, {100, 30}, {144, 38}, {160, 48}}
	checkAllProfilesAndSizes := func(label string, assertView func(t *testing.T, profile string, sz [2]int, plain string)) {
		t.Helper()
		for _, profile := range []string{"dark", "light", "no-color"} {
			setRenderProfile(t, profile)
			m.styles = NewStyles()
			for _, sz := range sizes {
				m.width, m.height = sz[0], sz[1]
				view := m.View()
				assertViewSize(t, view, sz[0], sz[1])
				if profile == "no-color" && strings.Contains(view, "\x1b[") {
					t.Fatalf("%s: NO_COLOR emitted ANSI escapes at %dx%d", label, sz[0], sz[1])
				}
				if assertView != nil {
					assertView(t, profile, sz, ansi.Strip(view))
				}
			}
		}
	}

	// 1. Multi-host workspace (All Hosts) shows compact [@All · 12h] badge without border overflow.
	checkAllProfilesAndSizes("all-hosts-workspace", func(t *testing.T, _ string, _ [2]int, plain string) {
		assertContains(t, plain, "[@All · 12h]")
	})

	// 2. Open Host Switcher Picker at 12 hosts: verify status dots, kind tags, counts, and scrolling viewport.
	m.width, m.height = 80, 24
	keys(t, m, "@")
	if m.dialog == nil || m.dialog.kind != "host-scope" {
		t.Fatalf("expected host-scope picker, got %+v", m.dialog)
	}
	checkAllProfilesAndSizes("picker-top", func(t *testing.T, _ string, _ [2]int, plain string) {
		assertContains(t, plain, "Host Scope", "All Hosts", "(12 hosts)", "●", "◌", "×", "○", "local", "peer", "ssh", "4·2")
	})

	// Scroll to the last host ("Render Farm Workstation 11") and verify scrolled picker fits all viewports.
	keys(t, m, "end")
	if m.dialog.index != 12 {
		t.Fatalf("end key in 12-host picker index = %d, want 12", m.dialog.index)
	}
	checkAllProfilesAndSizes("picker-scrolled-bottom", func(t *testing.T, _ string, _ [2]int, plain string) {
		assertContains(t, plain, "13/13 · 12h", "Render Farm Workstation 11", "3·2")
	})

	// Select "Win Workstation" (index 2) to verify truncated border badge ([@Win Workst…]) across all sizes.
	keys(t, m, "home", "j", "j", "enter")
	if m.dialog != nil || m.hostScope != "win-workstation" {
		t.Fatalf("selecting win-workstation failed: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
	checkAllProfilesAndSizes("scoped-long-host-workspace", func(t *testing.T, _ string, sz [2]int, plain string) {
		assertContains(t, plain, "[@Win Workst…]")
		if sz[0] == 144 {
			// Wide paneWorkspaces (31 cols) renders a truncated host badge right in the pane border without corruption.
			assertContains(t, plain, "[@Win Work")
		}
	})

	// Re-open picker and press '0' to jump back to All Hosts.
	keys(t, m, "@", "0")
	if m.dialog != nil || m.hostScope != "" {
		t.Fatalf("0 did not restore All Hosts: dialog=%+v scope=%q", m.dialog, m.hostScope)
	}
}

func TestRemoteTUIMultiDirectoryRootsEditorPeerAndSSH(t *testing.T) {
	// 1. Unit-verify remote roots parsing preserves POSIX, tilde, and Windows drive paths verbatim (no local Abs/expand).
	got, err := collectRemoteRoots([]string{`~/work/repos`}, "/srv/code\nD:\\Projects\\Game, ~/work/repos, C:\\Users\\Dev\\Src")
	if err != nil {
		t.Fatalf("collectRemoteRoots: %v", err)
	}
	want := []string{`~/work/repos`, `/srv/code`, `D:\Projects\Game`, `C:\Users\Dev\Src`}
	if !slices.Equal(got, want) {
		t.Fatalf("collectRemoteRoots = %q, want %q", got, want)
	}
	if _, err := collectRemoteRoots(nil, "/bad\x00path"); err == nil {
		t.Fatal("expected control character rejection in remote roots")
	}

	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "multi-root-client-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	// 2. Build a real loopback PeerHost sharing TWO distinct root directories (rootA, rootB).
	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repoA := filepath.Join(rootA, "grp-a", "repo-a")
	repoB := filepath.Join(rootB, "grp-b", "repo-b")
	remoteCfg := config.Default()
	remoteCfg.Roots = []string{rootA, rootB}
	remoteCfg.Groups.Order = []string{"grp-a", "grp-b", "other"}
	remoteBus := eventbus.New()
	remoteSvc := groveapp.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvc.Close)
	seedRepo(t, remoteSvc, repoA)
	seedRepo(t, remoteSvc, repoB)
	if _, err := remoteSvc.Workspace.ScanAll(t.Context()); err != nil {
		t.Fatal(err)
	}

	remoteMgr := remoteruntime.NewManager(remoteruntime.Options{
		Config:        remoteCfg,
		LocalServices: remoteSvc,
		LocalBus:      remoteBus,
		ClientVersion: groveSidecarVersion,
		AuthStoreDir:  filepath.Join(t.TempDir(), "multi-root-srv-auth"),
	})
	t.Cleanup(remoteMgr.Close)
	if _, err := remoteMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("SetPeerServerEnabled: %v", err)
	}
	pw, err := remoteMgr.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatalf("GeneratePairingInvite: %v", err)
	}

	// Client TUI app.
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	m.width, m.height = 120, 36

	// Open Settings -> Hosts & Roots and add Peer computer with initial subset root [rootA] via uncommitted draft on submit!
	drain(t, m, m.openSettings(settingsHosts))
	s := m.dialog.settings
	s.rail = false
	fields := m.settingsFields(s)
	addPeerIdx := slices.IndexFunc(fields, func(f settingField) bool { return f.label == "+ Add Peer computer…" })
	if addPeerIdx < 0 {
		t.Fatal("+ Add Peer computer field not found")
	}
	s.index = addPeerIdx
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.kind != "remote-host" || m.dialog.title != "Add Peer Computer" {
		t.Fatalf("expected Add Peer Computer remote-host dialog, got %+v", m.dialog)
	}
	// Render check at 80x24 and 120x36.
	for _, sz := range [][2]int{{80, 24}, {120, 36}} {
		m.width, m.height = sz[0], sz[1]
		assertViewSize(t, m.View(), sz[0], sz[1])
	}
	m.width, m.height = 120, 36

	// Field 0: Invite URI; Tab -> Field 1: Display Name; Tab -> Field 2: Remote Dir (uncommitted draft rootA); Enter!
	m.dialog.fields[0].value = pw.InviteURI
	keys(t, m, "tab", "Peer Box", "tab")
	m.dialog.fields[2].value = rootA
	keys(t, m, "enter")
	if len(s.next.Hosts) != 1 || !slices.Equal(s.next.Hosts[0].Roots, []string{rootA}) {
		t.Fatalf("paired host roots = %+v, want [%s]", s.next.Hosts, rootA)
	}
	// Attach sidebar-owned fields to verify Edit Peer preserves them!
	s.next.Hosts[0].PinnedRepos = []string{repoA}
	s.next.Hosts[0].HiddenRepos = []string{"/some/hidden"}
	s.next.Hosts[0].CollapsedGroups = []string{"grp-a"}

	// Press Ctrl+S to save & connect -> Peer should discover ONLY repoA (under rootA)!
	drain(t, m, special(m, tea.KeyCtrlS))
	peerID := m.cfg.Hosts[0].ID
	waitUntilTUI(t, 5*time.Second, "peer online with subset rootA (1 repo)", func() bool {
		snap, ok := m.remoteMgr.Snapshot(peerID)
		return ok && snap.Status == groveapp.HostOnline && len(snap.Repos) == 1 && snap.Repos[0].Path == repoA
	})

	// Now re-open Settings -> Hosts & Roots -> select Peer Box -> Edit host… -> add rootB via uncommitted draft -> Ctrl+S!
	drain(t, m, m.openSettings(settingsHosts))
	s = m.dialog.settings
	s.rail = false
	fields = m.settingsFields(s)
	peerFieldIdx := slices.IndexFunc(fields, func(f settingField) bool { return strings.Contains(f.label, "Peer Box") })
	if peerFieldIdx < 0 {
		t.Fatalf("Peer Box row not found in Remote settings: %+v", fields)
	}
	s.index = peerFieldIdx
	keys(t, m, "enter") // opens host actions picker ("Edit host…" is index 0)
	keys(t, m, "enter") // opens Edit Peer Computer dialog
	if m.dialog == nil || m.dialog.kind != "remote-host" || m.dialog.title != "Edit Peer Computer" {
		t.Fatalf("expected Edit Peer Computer dialog, got %+v", m.dialog)
	}
	if !slices.Equal(m.dialog.remoteRoots, []string{rootA}) {
		t.Fatalf("Edit Peer pre-populated roots = %v, want [%s]", m.dialog.remoteRoots, rootA)
	}
	// Tab to Add Remote Dir field, enter rootB as uncommitted draft, submit with Enter!
	keys(t, m, "tab")
	m.dialog.fields[m.dialog.rootField].value = rootB
	keys(t, m, "enter")
	if !slices.Equal(s.next.Hosts[0].Roots, []string{rootA, rootB}) {
		t.Fatalf("updated peer roots = %v, want [%s, %s]", s.next.Hosts[0].Roots, rootA, rootB)
	}
	// Sidebar-owned fields must be preserved!
	if !slices.Equal(s.next.Hosts[0].PinnedRepos, []string{repoA}) ||
		!slices.Equal(s.next.Hosts[0].HiddenRepos, []string{"/some/hidden"}) ||
		!slices.Equal(s.next.Hosts[0].CollapsedGroups, []string{"grp-a"}) {
		t.Fatalf("Edit Peer clobbered sidebar-owned fields: %+v", s.next.Hosts[0])
	}

	// Save Settings -> Peer reconnects/rescans with updated HelloRequest.Roots ([rootA, rootB]) -> discovers BOTH repos!
	drain(t, m, special(m, tea.KeyCtrlS))
	waitUntilTUI(t, 5*time.Second, "peer rescanned with [rootA, rootB] (2 repos)", func() bool {
		snap, ok := m.remoteMgr.Snapshot(peerID)
		if !ok || snap.Status != groveapp.HostOnline || len(snap.Repos) != 2 {
			return false
		}
		var paths []string
		for _, r := range snap.Repos {
			paths = append(paths, r.Path)
		}
		return slices.Contains(paths, repoA) && slices.Contains(paths, repoB)
	})

	// 3. Test SSH Add + Multi-dir list operations (Ctrl+A add, Tab to list, 'e' edit, 'd' remove) + Edit SSH preserving sidebar fields & unnormalized paths.
	drain(t, m, m.openSettings(settingsHosts))
	s = m.dialog.settings
	s.rail = false
	fields = m.settingsFields(s)
	addSSHIdx := slices.IndexFunc(fields, func(f settingField) bool { return f.label == "+ Add Linux SSH host…" })
	s.index = addSSHIdx
	keys(t, m, "enter")
	keys(t, m, "Linux Build", "tab", "dev@build-01", "tab")
	// Add two roots via Ctrl+A (including tilde and Windows-style verbatim path), then leave a third in uncommitted draft!
	m.dialog.fields[m.dialog.rootField].value = "~/work/a, /srv/b"
	drain(t, m, special(m, tea.KeyCtrlA))
	if !slices.Equal(m.dialog.remoteRoots, []string{"~/work/a", "/srv/b"}) {
		t.Fatalf("Ctrl+A did not commit roots: %v", m.dialog.remoteRoots)
	}
	// Tab past Remote Bin to the Remote Dirs list, remove "/srv/b", then leave "/opt/c" in draft on submit.
	keys(t, m, "tab", "tab", "d")
	if !slices.Equal(m.dialog.remoteRoots, []string{"~/work/a"}) {
		t.Fatalf("d on root list did not remove selected root: %v", m.dialog.remoteRoots)
	}
	// Shift+Tab back to Remote Bin, Shift+Tab to Add Remote Dir, paste newline-separated paths and submit!
	keys(t, m, "shift+tab", "shift+tab")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/opt/c\nD:\\win\\proj"), Paste: true})
	keys(t, m, "enter")
	sshIdx := slices.IndexFunc(s.next.Hosts, func(h config.HostConfig) bool { return h.SSHTarget == "dev@build-01" })
	if sshIdx < 0 {
		t.Fatalf("SSH host not added: %+v", s.next.Hosts)
	}
	wantSSHRoots := []string{"~/work/a", "/opt/c", `D:\win\proj`}
	if !slices.Equal(s.next.Hosts[sshIdx].Roots, wantSSHRoots) {
		t.Fatalf("SSH roots = %q, want unnormalized %q", s.next.Hosts[sshIdx].Roots, wantSSHRoots)
	}
	// Attach sidebar-owned fields + AllowAutoStart and verify Edit SSH preserves them!
	s.next.Hosts[sshIdx].AllowAutoStart = true
	s.next.Hosts[sshIdx].HiddenDirs = []string{"legacy"}
	s.next.Hosts[sshIdx].PinnedRepos = []string{"~/work/a/core"}
	s.next.Hosts[sshIdx].CollapsedGroups = []string{"tools"}
	fields = m.settingsFields(s)
	sshFieldIdx := slices.IndexFunc(fields, func(f settingField) bool { return strings.Contains(f.label, "Linux Build") })
	s.index = sshFieldIdx
	keys(t, m, "enter", "enter") // actions -> Edit host…
	if m.dialog == nil || m.dialog.title != "Edit Linux SSH Host" {
		t.Fatalf("expected Edit Linux SSH Host dialog, got %+v", m.dialog)
	}
	m.dialog.fields[0].value = "Linux Build Renamed"
	keys(t, m, "enter")
	edited := s.next.Hosts[sshIdx]
	if edited.Name != "Linux Build Renamed" || !edited.AllowAutoStart ||
		!slices.Equal(edited.HiddenDirs, []string{"legacy"}) ||
		!slices.Equal(edited.PinnedRepos, []string{"~/work/a/core"}) ||
		!slices.Equal(edited.CollapsedGroups, []string{"tools"}) ||
		!slices.Equal(edited.Roots, wantSSHRoots) {
		t.Fatalf("Edit SSH host lost preserved fields: %+v", edited)
	}
}
