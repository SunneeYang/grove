package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

func TestCompositeModalKeepsWideGlyphBoundariesAndStripsControls(t *testing.T) {
	useDarkTrueColor(t)
	base := "\x1b[31mab界123界cd\x1b[0m"
	base = base + "\n" + base + "\n" + "safe\x1b]52;c;hidden\x07\x01\tend"
	modal := lipgloss.NewStyle().Foreground(tuiAccent).Render("HELLO")
	for _, dim := range []lipgloss.Style{
		lipgloss.NewStyle(), lipgloss.NewStyle().Foreground(tuiBackdropFg).Background(tuiBackdropBg),
	} {
		view := compositeModal(base, modal, 11, 3, dim)
		assertViewSize(t, view, 11, 3)
		got := strings.Split(ansi.Strip(view), "\n")
		if got[0] != "ab界123界cd" || got[1] != "ab HELLO cd" || got[2] != "safe�   end" {
			t.Fatalf("composite rows = %q", got)
		}
		if strings.ContainsAny(view, "\x01\x07\t") || strings.Contains(view, "\x1b]") || strings.Contains(view, "\x1b[31m") {
			t.Fatalf("base controls escaped the compositor: %q", view)
		}
	}
}

func TestV24PaletteAndDynamicOpenIn(t *testing.T) {
	_, m := appFixture(t, "alpha")
	oldCfg := m.cfg
	cfg := m.cfg.Clone()
	cfg.External = config.ExternalConfig{Editor: "My Editor", ExtraEditors: []string{"Extra Editor"}, GitGUI: "My Git", Terminal: "My Terminal"}
	m.cfg = &cfg
	nextSvc, _ := groveapp.RebuildServices(m.svc, oldCfg, &cfg, m.bus)
	m.svc.CloseReplaced(nextSvc)
	m.svc = nextSvc
	var clipboard bytes.Buffer
	m.output = &clipboard

	keys(t, m, ":")
	drain(t, m, special(m, tea.KeyEnd))
	assertContains(t, ansi.Strip(m.View()), "Command Palette", "◆ █")
	keys(t, m, "opni")
	actions := filterActions(m.paletteActions(), m.dialog.query)
	if len(actions) == 0 || actions[0].key != "o" {
		t.Fatalf("fuzzy results = %+v", actions)
	}
	keys(t, m, "enter")
	items := m.openInItems()
	var labels []string
	for _, item := range items {
		labels = append(labels, item.label)
	}
	expect := []string{"My Editor", "Extra Editor", "lazygit", "My Git", "My Terminal", workspace.FileManagerName(), "Copy Path", "Open MR / PR in Browser", "Configure Apps…"}
	if m.dialog.kind != "open-in" || !slices.Equal(labels, expect) {
		t.Fatalf("open in = %s %q", m.dialog.kind, labels)
	}
	keys(t, m, "7")
	if m.dialog != nil || !strings.HasPrefix(clipboard.String(), "\x1b]52;c;") || m.toast.text != "Copied path" {
		t.Fatalf("copy path = %+v %q %q", m.dialog, clipboard.String(), m.toast.text)
	}
	keys(t, m, "o", "9")
	if m.dialog.kind != "settings" || m.dialog.settings.tab != settingsWorkflow || m.apps == nil {
		t.Fatalf("configure apps destination = %+v", m.dialog)
	}
	keys(t, m, "esc")
	drain(t, m, special(m, tea.KeyCtrlK))
	keys(t, m, "focus refs", "enter")
	if m.focus != paneRefs {
		t.Fatal("palette did not run Focus Refs")
	}
	m.data.op.InProgress = true
	if actions := m.paletteActions(); actions[0].key != "C" || actions[1].key != "A" {
		t.Fatalf("operation actions were not promoted: %+v", actions[:2])
	}
}

func TestV24SettingsSaveAndOnboarding(t *testing.T) {
	useDarkTrueColor(t)
	w, m := appFixture(t, "alpha")
	m.configPath, m.systemDark = w.configPath, true
	highlight, bus := m.svc.Highlighter, m.bus
	m.width = 80
	keys(t, m, ",")
	if m.dialog == nil || m.dialog.settings == nil || m.dialog.settings.tab != settingsHosts {
		t.Fatalf("',' should open Hosts & Roots tab, got %+v", m.dialog)
	}
	// Wrap back twice to Appearance (0 -> 5 -> 4) and toggle light theme live.
	keys(t, m, "[", "[")
	if m.dialog.settings.tab != settingsAppearance {
		t.Fatalf("expected Appearance tab, got %d", m.dialog.settings.tab)
	}
	drain(t, m, special(m, tea.KeyRight))
	if lipgloss.HasDarkBackground() || m.cfg.UI.Appearance != "light" {
		t.Fatalf("live appearance = %q, dark = %v", m.cfg.UI.Appearance, lipgloss.HasDarkBackground())
	}
	saved, err := config.Load(m.configPath)
	if err != nil || saved.UI.Appearance != "light" {
		t.Fatalf("saved appearance = %+v, %v", saved, err)
	}
	// Wrap forward twice to Hosts & Roots (4 -> 5 -> 0), edit Group order, and Ctrl+S save.
	keys(t, m, "]", "]")
	groupIdx := slices.IndexFunc(m.settingsFields(m.dialog.settings), func(f settingField) bool { return f.label == "Group order" })
	if groupIdx < 0 {
		t.Fatal("Group order field missing in Hosts & Roots")
	}
	m.dialog.settings.index = groupIdx
	keys(t, m, "enter", "ctrl+u", "beta, alpha", "enter")
	drain(t, m, special(m, tea.KeyCtrlS))
	saved, err = config.Load(m.configPath)
	if err != nil || !slices.Equal(saved.Groups.Order, []string{"beta", "alpha"}) || m.dialog != nil {
		t.Fatalf("workspace save = %+v, %v, dialog=%+v", saved, err, m.dialog)
	}
	if m.svc.Highlighter != highlight || m.bus != bus || m.toast.text != "Settings saved" || len(m.repos) != 2 {
		t.Fatal("settings did not reuse shared services, rescan, and report success")
	}
	// Open Settings -> Workflow & Diff (0 -> 1 -> 2), test installed editor picker & Workflow/Health fields.
	keys(t, m, ",", "]", "]")
	if m.dialog.settings.tab != settingsWorkflow {
		t.Fatalf("expected Workflow & Diff tab, got %d", m.dialog.settings.tab)
	}
	wfFields := m.settingsFields(m.dialog.settings)
	for _, wantLabel := range []string{"Default editor", "Default pull mode", "Commit sort order", "Worktree template", "Default diff mode", "Max file bytes", "Max file lines"} {
		if !slices.ContainsFunc(wfFields, func(f settingField) bool { return f.label == wantLabel }) {
			t.Fatalf("Workflow & Diff missing %q: %+v", wantLabel, wfFields)
		}
	}
	m.apps = &workspace.InstalledApps{Editors: []string{"Installed Test Editor"}}
	keys(t, m, "enter", ">", "enter")
	if m.dialog.settings.next.External.Editor != "Installed Test Editor" {
		t.Fatal("installed app choice did not update the draft")
	}
	keys(t, m, "]")
	if m.dialog.settings.tab != settingsHealth {
		t.Fatalf("expected Health & Scan tab, got %d", m.dialog.settings.tab)
	}
	healthFields := m.settingsFields(m.dialog.settings)
	for _, wantLabel := range []string{"Max scan depth", "Scan concurrency", "Fetch concurrency", "Skip dirs", "Warn .git size (MB)", "Warn LFS size (MB)", "fsmonitor min files", "Cleanable ref prefixes"} {
		if !slices.ContainsFunc(healthFields, func(f settingField) bool { return f.label == wantLabel }) {
			t.Fatalf("Health & Scan missing %q: %+v", wantLabel, healthFields)
		}
	}
	keys(t, m, "r", "esc")
	if m.cfg.External.Editor == "Installed Test Editor" {
		t.Fatal("reverted draft changed the live config")
	}

	newPath := filepath.Join(t.TempDir(), "grove.toml")
	path, empty, err := loadInteractiveConfig(newPath)
	if err != nil || path != newPath || len(empty.Roots) != 0 {
		t.Fatalf("fresh config = %q %+v %v", path, empty, err)
	}
	emptySvc := groveapp.NewServices(empty, nil)
	t.Cleanup(emptySvc.Close)
	emptyApp := newApp(t.Context(), empty, emptySvc, nil, "")
	emptyApp.configPath = newPath
	if emptyApp.Init() != nil || emptyApp.dialog.kind != "onboarding" {
		t.Fatal("initial scan was not deferred")
	}
	keys(t, emptyApp, "enter")
	if emptyApp.dialog.err == nil {
		t.Fatal("onboarding accepted an empty workspace")
	}
	keys(t, emptyApp, ".", "d", "a", w.cfg.Roots[0], "enter", "enter")
	saved, err = config.Load(newPath)
	if err != nil || !slices.Equal(saved.Roots, w.cfg.Roots) || emptyApp.dialog != nil || len(emptyApp.repos) != 2 {
		t.Fatalf("onboarding save = %+v %v, dialog=%+v, repos=%d", saved, err, emptyApp.dialog, len(emptyApp.repos))
	}

	// Remote-only TUI onboarding: add Linux SSH host via 's', save with Enter, and skip onboarding on relaunch.
	remotePath := filepath.Join(t.TempDir(), "remote-only.toml")
	_, remoteEmpty, err := loadInteractiveConfig(remotePath)
	if err != nil || !remoteEmpty.NeedsOnboarding() {
		t.Fatalf("fresh remote config = %+v %v", remoteEmpty, err)
	}
	remoteSvc := groveapp.NewServices(remoteEmpty, nil)
	t.Cleanup(remoteSvc.Close)
	remoteApp := newApp(t.Context(), remoteEmpty, remoteSvc, nil, "")
	remoteApp.configPath = remotePath
	if remoteApp.dialog == nil || remoteApp.dialog.kind != "onboarding" {
		t.Fatalf("expected onboarding dialog, got %+v", remoteApp.dialog)
	}
	keys(t, remoteApp, "p")
	if remoteApp.dialog == nil || remoteApp.dialog.kind != "remote-host" || remoteApp.dialog.title != "Add Peer Computer" {
		t.Fatalf("'p' should open Add Peer Computer dialog from onboarding, got %+v", remoteApp.dialog)
	}
	keys(t, remoteApp, "esc")
	if remoteApp.dialog == nil || remoteApp.dialog.kind != "onboarding" {
		t.Fatalf("Esc from peer dialog should return to onboarding, got %+v", remoteApp.dialog)
	}
	keys(t, remoteApp, "s")
	if remoteApp.dialog == nil || remoteApp.dialog.kind != "remote-host" || remoteApp.dialog.title != "Add Linux SSH Host" {
		t.Fatalf("'s' should open Add Linux SSH Host dialog from onboarding, got %+v", remoteApp.dialog)
	}
	// Fill Display Name + Tab + SSH Target + Enter to add host to onboarding draft, then disable before saving so test doesn't dial SSH.
	keys(t, remoteApp, "Build Box", "tab", "dev@build-box", "enter")
	if remoteApp.dialog == nil || remoteApp.dialog.kind != "onboarding" || len(remoteApp.dialog.settings.next.Hosts) != 1 {
		t.Fatalf("adding SSH host in onboarding failed: dialog=%+v", remoteApp.dialog)
	}
	remoteApp.dialog.settings.next.Hosts[0].Enabled = false
	keys(t, remoteApp, "enter")
	savedRemote, err := config.Load(remotePath)
	if err != nil || len(savedRemote.Roots) != 0 || len(savedRemote.Hosts) != 1 || savedRemote.NeedsOnboarding() || remoteApp.dialog != nil {
		t.Fatalf("remote-only onboarding save = %+v %v, dialog=%+v", savedRemote, err, remoteApp.dialog)
	}
}

func TestV24FolderOperationsAndDiscardAll(t *testing.T) {
	w, m := appFixture(t, "alpha")
	for _, file := range []string{"folder/first.txt", "folder/nested/second.txt", "folder-peer/keep.txt"} {
		writeFile(t, w.dirty, file, "fixture\n")
	}
	keys(t, m, "R")
	drain(t, m, m.showStage(stageChanges))
	selectFolder := func(staged bool) {
		t.Helper()
		i := slices.IndexFunc(m.stage.fileRows(), func(r stageFileRow) bool {
			return r.key != "" && r.label == "folder" && r.staged == staged
		})
		if i < 0 {
			t.Fatal("folder row missing")
		}
		m.stage.fileCursor = i
	}
	rows := m.stage.fileRows()
	if !rows[0].header || rows[0].staged {
		t.Fatalf("expected unstaged section first: %+v", rows[0])
	}
	selectFolder(false)
	key := m.stage.fileRows()[m.stage.fileCursor].key
	keys(t, m, "enter")
	if !m.stage.folders[key] {
		t.Fatal("Enter did not collapse folder")
	}
	keys(t, m, "space")
	if _, count := m.stage.filesUnder("folder", true); count != 2 || m.active.repo.StagedCount != 3 {
		t.Fatal("folder stage omitted descendant files or included a neighboring folder")
	}
	selectFolder(true)
	keys(t, m, "space")
	if _, count := m.stage.filesUnder("folder", false); count != 2 {
		t.Fatal("folder unstage did not restore both paths")
	}
	selectFolder(false)
	keys(t, m, "d")
	assertContains(t, m.dialog.description, "Discard all 2 unstaged file(s) in folder/?")
	keys(t, m, "esc")
	if _, err := os.Stat(filepath.Join(w.dirty, "folder/first.txt")); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "d", "enter", "esc")
	if _, err := os.Stat(filepath.Join(w.dirty, "folder")); !os.IsNotExist(err) {
		t.Fatalf("discard did not prune the empty untracked folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.dirty, "folder-peer/keep.txt")); err != nil {
		t.Fatalf("discard affected a sibling: %v", err)
	}
	keys(t, m, "D")
	assertContains(t, m.dialog.description, "Discard ALL 3 unstaged & untracked changes?")
	keys(t, m, "enter", "esc")
	if _, count := m.stage.filesUnder("", false); count != 0 || m.active.repo.StagedCount != 1 {
		t.Fatalf("discard all affected the index or left working tree changes: %+v", m.data.changes)
	}
}

func TestV24CommitSubjectDescriptionAndAmend(t *testing.T) {
	w, m := appFixture(t, "alpha")
	drain(t, m, m.showStage(stageChanges))
	subject := strings.Repeat("界", 51)
	keys(t, m, "c", subject)
	assertContains(t, ansi.Strip(m.View()), "51/50 ▲")
	keys(t, m, "tab", "first line", "enter", "second line")
	drain(t, m, special(m, tea.KeyCtrlS))
	detail, err := w.svc.History.GetCommitDetail(t.Context(), w.dirty, "HEAD")
	if err != nil || detail.Subject != subject || strings.TrimSpace(detail.Body) != "first line\nsecond line" {
		t.Fatalf("commit message = %+v %v", detail, err)
	}
	keys(t, m, "esc", "c", "shift+tab", "space")
	if !m.dialog.checked(0) || m.dialog.value(0) != subject || m.dialog.value(1) != "first line\nsecond line" {
		t.Fatalf("amend fields = %+v", m.dialog)
	}
	keys(t, m, "tab", "ctrl+u", "Changed subject")
	drain(t, m, special(m, tea.KeyCtrlD))
	detail, err = w.svc.History.GetCommitDetail(t.Context(), w.dirty, "HEAD")
	if err != nil || detail.Subject != "Changed subject" || strings.TrimSpace(detail.Body) != "first line\nsecond line" {
		t.Fatalf("amended message = %+v %v", detail, err)
	}
}

func TestV24FeedbackAndWatcher(t *testing.T) {
	w, m := appFixture(t, "alpha")
	var scheduled []int
	m.toastTimer = func(id int) tea.Cmd {
		scheduled = append(scheduled, id)
		return nil
	}
	m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	if len(scheduled) != 0 {
		t.Fatal("idle UI scheduled a timer")
	}
	m.Update(clipboardMsg{short: "first"})
	m.Update(clipboardMsg{short: "second"})
	m.Update(toastExpireMsg{scheduled[0]})
	if len(scheduled) != 2 || m.toast.text != "Copied second" {
		t.Fatal("stale message cleared the newer toast")
	}
	m.Update(toastExpireMsg{scheduled[1]})
	if m.toast.text != "" {
		t.Fatal("current message did not expire toast")
	}
	m.busy = "Scanning repositories…"
	m.Update(clipboardMsg{short: "queued"})
	if len(scheduled) != 2 {
		t.Fatal("toast expired before the busy strip could show it")
	}
	m.busy = ""
	m.Update(tea.WindowSizeMsg{Width: 144, Height: 40})
	if len(scheduled) != 3 {
		t.Fatal("toast was not armed when the operation completed")
	}
	m.Update(externalErrorMsg{errors.New("push rejected\nfull stderr \x1b]52;c;malicious\x07")})
	m.Update(clipboardMsg{short: "third"})
	if bar := ansi.Strip(m.topBar()); !strings.Contains(bar, "[!] Details") || strings.Contains(bar, "Copied third") {
		t.Fatalf("status priority = %q", bar)
	}
	keys(t, m, "!")
	assertContains(t, ansi.Strip(m.View()), "Error Details", "full stderr")
	keys(t, m, "esc")
	if m.lastErr == nil {
		t.Fatal("closing error details dismissed the badge")
	}
	keys(t, m, "!", "d")
	if m.lastErr != nil || m.dialog != nil {
		t.Fatal("d did not dismiss error")
	}
	_, cmd := m.Update(fetchDoneMsg{result: model.BatchResult{Failed: 1, Skipped: 1, Items: []model.BatchItemResult{
		{RepoPath: w.dirty, RepoName: "dirty-repo", Output: "uncommitted", Skipped: true},
		{RepoPath: w.clean, RepoName: "clean-repo", Error: "remote rejected"},
	}}})
	drain(t, m, cmd)
	if m.dialog.kind != "batch-report" || m.lastBatch[0].RepoName != "clean-repo" {
		t.Fatalf("report order = %+v", m.lastBatch)
	}
	keys(t, m, "enter")
	if m.active.target() != w.clean || m.focus != paneStage || m.current().repoPath() != w.clean {
		t.Fatal("batch report did not open and select the affected repository")
	}
	keys(t, m, "!")
	if m.dialog.kind != "batch-report" {
		t.Fatal("batch report could not be reopened")
	}
	keys(t, m, "esc")
	writeFile(t, w.clean, "watcher.go", "package baseline\n")
	_, cmd = m.Update(watcherRepoMsg{path: w.clean})
	if cmd == nil {
		t.Fatal("watcher event did not schedule refresh")
	}
	drain(t, m, cmd)
	if !slices.ContainsFunc(m.data.changes, func(f model.FileChange) bool { return f.Path == "watcher.go" }) {
		t.Fatal("active repo did not reload after watcher refresh")
	}
	m.busy = "mutating"
	if _, cmd := m.Update(watcherRepoMsg{path: w.clean}); cmd != nil {
		t.Fatal("watcher refreshed while a write was running")
	}
}

func TestV24MouseRouting(t *testing.T) {
	w, m := appFixture(t, "")
	m.width, m.height = 144, 40
	click := func(x, y int) {
		t.Helper()
		_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		drain(t, m, cmd)
	}
	workspaceRect := m.layoutRects().panes[paneWorkspaces].inner()
	i := slices.IndexFunc(m.rows, func(row repoRow) bool { return row.repoPath() == w.clean })
	click(workspaceRect.x+1, workspaceRect.y+i)
	if m.focus != paneWorkspaces || m.current().repoPath() != w.clean {
		t.Fatal("workspace click selected the wrong row")
	}
	click(workspaceRect.x+1, workspaceRect.y+i)
	if m.focus != paneStage || m.active.target() != w.clean {
		t.Fatal("double click did not activate workspace row")
	}
	keys(t, m, ",")
	modal := m.dialogLayout(m.width, m.height)
	_, navTabs := settingsNavRows(m.dialog.settings.tab, m.settingsCapacity(), m.styles)
	workflowRow := slices.Index(navTabs, settingsWorkflow)
	if workflowRow < 0 {
		t.Fatalf("Workflow & Diff row missing from grouped settings nav: %v", navTabs)
	}
	click(modal.x+4, modal.y+1+workflowRow)
	if m.dialog.settings.tab != settingsWorkflow {
		t.Fatalf("settings rail click did not select Workflow & Diff tab: got %d", m.dialog.settings.tab)
	}
	// Clicking a section header row in Workflow & Diff should not panic or select an invalid index;
	// clicking Default pull mode row should toggle its choice cleanly.
	_, _, lineFields := m.settingsFieldRows(m.dialog.settings, modal.w-6-19, m.settingsCapacity())
	pullFieldIdx := slices.IndexFunc(m.settingsFields(m.dialog.settings), func(f settingField) bool { return f.label == "Default pull mode" })
	pullRow := slices.Index(lineFields, pullFieldIdx)
	if pullRow < 0 {
		t.Fatalf("Default pull mode row missing from lineFields: %v", lineFields)
	}
	prevPull := m.dialog.settings.next.UI.PullStrategy
	click(modal.x+3+19+2, modal.y+1+pullRow)
	if m.dialog.settings.next.UI.PullStrategy == prevPull {
		t.Fatalf("clicking Default pull mode did not cycle pull strategy (still %q)", prevPull)
	}
	click(0, 0)
	if m.dialog != nil {
		t.Fatal("clicking the dimmed backdrop did not close settings")
	}
	m.Update(externalErrorMsg{errors.New("test error")})
	click(m.width-4, 0)
	if m.dialog == nil || m.dialog.kind != "error-details" {
		t.Fatal("status badge did not open error details")
	}
	click(0, 0)
	for i := range 55 {
		path := fmt.Sprintf("/fixture/repo-%02d", i)
		m.repos = append(m.repos, model.RepoSummary{Path: path, Name: filepath.Base(path), Group: "extra"})
	}
	m.rebuildRows()
	_, cmd := m.Update(tea.MouseMsg{X: workspaceRect.x + 1, Y: workspaceRect.y + 1, Button: tea.MouseButtonWheelDown})
	if cmd != nil || m.focus != paneStage || m.viewports[viewportRepos].start != 3 {
		t.Fatalf("wheel changed focus or scrolled the wrong distance: focus=%v state=%+v", m.focus, m.viewports)
	}
	m.jumpFocus(paneRefs)
	m.stage.split = false
	m.stage.lines, m.stage.offset = make([]model.DiffLine, 100), 0
	diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
	_, cmd = m.Update(tea.MouseMsg{X: diffRect.x, Y: diffRect.y + 1, Button: tea.MouseButtonWheelDown})
	if cmd != nil || m.focus != paneRefs || m.stage.offset != 3 {
		t.Fatalf("diff wheel routed incorrectly: focus=%v offset=%d", m.focus, m.stage.offset)
	}

}

func TestV24NoHardcodedAppLabels(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("list TUI files: %v", err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		defaults := config.Default().External
		for _, stale := range []string{defaults.GitGUI, defaults.Editor} {
			for _, line := range strings.Split(string(content), "\n") {
				if strings.Contains(line, "\""+stale+"\"") || strings.Contains(line, " "+stale+" ·") {
					t.Errorf("%s hardcodes %s: %s", file, stale, line)
				}
			}
		}
	}
}

func TestV24ChromeRespectsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	previous := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	lipgloss.SetDefaultRenderer(lipgloss.NewRenderer(io.Discard))
	cfg := config.Default()
	svc := groveapp.NewServices(cfg, nil)
	t.Cleanup(svc.Close)
	m := newApp(t.Context(), cfg, svc, nil, "")
	m.busy = ""
	drain(t, m, m.openSettings(settingsAppearance))
	for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 19, Height: 6}, {Width: 80, Height: 24}, {Width: 144, Height: 40}} {
		m.Update(size)
		view := m.View()
		assertViewSize(t, view, size.Width, size.Height)
		if strings.Contains(view, "\x1b[") {
			t.Fatalf("NO_COLOR view contains SGR: %q", view)
		}
	}
}

func TestTUIWorkflowAndVisualUpgrades(t *testing.T) {
	w, m := appFixture(t, "")
	m.width, m.height = 144, 40
	var clipboard bytes.Buffer
	m.output = &clipboard

	// 1. Slash-delimited branch folder tree, Healthy=Silence on clean Local Changes, and ref copy (y).
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.dirty, "feature/alpha", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Branch.CreateBranch(t.Context(), w.dirty, "feature/beta", "HEAD", false); err != nil {
		t.Fatal(err)
	}
	keys(t, m, "R")
	rows := m.refRows()
	dirIdx := slices.IndexFunc(rows, func(r refRow) bool { return r.kind == "branch-dir" && r.name == "feature" && r.count == 2 })
	if dirIdx < 0 {
		t.Fatalf("expected collapsible branch-dir for feature/*: %+v", rows)
	}
	// Toggle branch folder collapse and re-expand.
	keys(t, m, "2")
	m.refIndex = dirIdx
	keys(t, m, "space")
	if slices.ContainsFunc(m.refRows(), func(r refRow) bool { return r.name == "feature/alpha" }) {
		t.Fatal("collapsing branch-dir did not hide nested branches")
	}
	keys(t, m, "space")
	chooseRef(t, m, "branch", "feature/alpha")
	keys(t, m, "y")
	if want := base64.StdEncoding.EncodeToString([]byte("feature/alpha")); !strings.Contains(clipboard.String(), want) {
		t.Fatalf("ref copy got %q, want %q", clipboard.String(), want)
	}

	// 2. Quick stage toggle (\), workspace group Enter fold with dirty summary, and Ctrl+W input erase.
	keys(t, m, "\\")
	if m.stage.mode != stageChanges {
		t.Fatalf("\\ did not switch to Local Changes: %v", m.stage.mode)
	}
	keys(t, m, "\\")
	if m.stage.mode != stageCommits {
		t.Fatalf("\\ did not switch back to All Commits: %v", m.stage.mode)
	}
	keys(t, m, "1", "<", "enter")
	if !m.folded[m.rows[0].group] {
		t.Fatal("Enter on workspace group header did not fold group")
	}
	assertContains(t, ansi.Strip(m.workspaceRow(m.rows[0], true, 34)), "dirty")
	keys(t, m, "enter")
	if got := editInput("hello world  ", tea.KeyMsg{Type: tea.KeyCtrlW}); got != "hello " {
		t.Fatalf("Ctrl+W editInput = %q, want %q", got, "hello ")
	}

	// 3. Command Palette dynamic targets (repos, worktrees, branches + Checkout ranking) & Ctrl+N navigation.
	keys(t, m, ":", "checkout feature/alpha")
	actions := filterActions(m.paletteActions(), m.dialog.query)
	if len(actions) == 0 || actions[0].scope != "checkout-branch" || actions[0].subtarget != "feature/alpha" {
		t.Fatalf("checkout query did not rank checkout-branch first: %+v", actions)
	}
	drain(t, m, special(m, tea.KeyCtrlU))
	keys(t, m, "clean-repo")
	actions = filterActions(m.paletteActions(), m.dialog.query)
	if len(actions) == 0 || actions[0].scope != "select-repo" || actions[0].target != w.clean {
		t.Fatalf("palette missing repo target: %+v", actions)
	}
	drain(t, m, special(m, tea.KeyCtrlN))
	drain(t, m, special(m, tea.KeyCtrlP))
	keys(t, m, "enter")
	if m.active.target() != w.clean || m.focus != paneStage {
		t.Fatalf("palette repo jump failed: active=%q focus=%v", m.active.target(), m.focus)
	}
	// Clean repo Local Changes row omits amber 0 count.
	if line := ansi.Strip(m.refLines(m.refRows(), 28, 2)[0]); strings.Contains(line, " 0") {
		t.Fatalf("clean repo Local Changes showed zero count: %q", line)
	}

	// 4. In-diff search (/ + n/N + Esc), hunk code copy (y), Discard Active Hunk (d), and Enter dismisses Result dialog.
	var baseSrc strings.Builder
	baseSrc.WriteString("package multi\n\n")
	for i := range 40 {
		fmt.Fprintf(&baseSrc, "var Line%02d = %d\n", i, i)
	}
	writeFile(t, w.clean, "hunks.go", baseSrc.String())
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"hunks.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Multi-hunk fixture"}); err != nil {
		t.Fatal(err)
	}
	edited := strings.NewReplacer("var Line02 = 2", "var NeedleOne = 2", "var Line35 = 35", "var NeedleTwo = 35").Replace(baseSrc.String())
	writeFile(t, w.clean, "hunks.go", edited)
	keys(t, m, "R", "\\")
	selectFile(t, m, "hunks.go", false)
	clipboard.Reset()
	keys(t, m, "y")
	if want := base64.StdEncoding.EncodeToString([]byte("hunks.go")); !strings.Contains(clipboard.String(), want) {
		t.Fatalf("file path copy got %q", clipboard.String())
	}
	keys(t, m, "tab")
	if len(m.stage.visibleHunks) != 2 {
		t.Fatalf("expected 2 hunks, got %d", len(m.stage.visibleHunks))
	}
	keys(t, m, "/", "Needle", "enter")
	if len(m.stage.diffMatches) != 2 || m.stage.diffMatch != 0 {
		t.Fatalf("diff search matches = %v idx=%d", m.stage.diffMatches, m.stage.diffMatch)
	}
	assertContains(t, ansi.Strip(strings.Join(m.patchLines(88, 20), "\n")), "/Needle 1/2")
	keys(t, m, "n")
	if m.stage.diffMatch != 1 {
		t.Fatalf("n did not advance diff match: %d", m.stage.diffMatch)
	}
	keys(t, m, "esc")
	if m.stage.diffQuery != "" {
		t.Fatal("Esc did not clear diff search")
	}
	// Copy active hunk code (second hunk), then discard only the second hunk.
	clipboard.Reset()
	keys(t, m, "y")
	encoded := strings.TrimSuffix(strings.TrimPrefix(clipboard.String(), "\x1b]52;c;"), "\x07")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !strings.Contains(string(decoded), "NeedleTwo") {
		t.Fatalf("hunk code copy = %q (%v), want NeedleTwo", string(decoded), err)
	}
	keys(t, m, "d")
	if m.dialog == nil || m.dialog.title != "Discard Hunk" {
		t.Fatalf("d in unstaged diff did not open Discard Hunk: %+v", m.dialog)
	}
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.kind != "results" {
		t.Fatalf("discard hunk did not show results: %+v", m.dialog)
	}
	keys(t, m, "enter")
	if m.dialog != nil {
		t.Fatal("Enter did not dismiss results modal")
	}
	afterBytes, err := os.ReadFile(filepath.Join(w.clean, "hunks.go"))
	if err != nil {
		t.Fatal(err)
	}
	after := string(afterBytes)
	if !strings.Contains(after, "NeedleOne") || strings.Contains(after, "NeedleTwo") {
		t.Fatalf("DiscardHunk did not selectively revert second hunk:\n%s", after)
	}

	// 5. Commit >72 danger counter, Ready-to-continue banner, minimap drag scrub, and clean modal border.
	keys(t, m, "c", strings.Repeat("x", 73))
	assertContains(t, ansi.Strip(m.View()), "73/50 ✕")
	keys(t, m, "esc")
	m.dialog = &dialog{kind: "help"}
	helpTop := strings.SplitN(ansi.Strip(m.dialogView(100, 30)), "\n", 2)[0]
	if strings.Contains(helpTop, "─  ─╮") {
		t.Fatalf("empty modal context left blank gap in top border: %q", helpTop)
	}
	m.dialog = nil
	m.data.op = model.RepoOperationState{Kind: model.OpMerge, InProgress: true}
	assertContains(t, ansi.Strip(m.conflictBanner(80)), "READY TO CONTINUE")
	m.data.op = model.RepoOperationState{}
	// First click on toast pill dismisses it; next click on mode pill toggles stage.
	_, cmd := m.Update(tea.MouseMsg{X: m.width - 4, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drain(t, m, cmd)
	if m.toast.text != "" {
		t.Fatalf("clicking toast did not dismiss it: %q", m.toast.text)
	}
	_, cmd = m.Update(tea.MouseMsg{X: m.width - 4, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drain(t, m, cmd)
	if m.stage.mode != stageCommits {
		t.Fatalf("top bar mode pill click did not toggle stage: %v", m.stage.mode)
	}
	keys(t, m, "\\")
	m.stage.focus, m.stage.split = stageDiff, false
	m.stage.lines = make([]model.DiffLine, 100)
	diffRect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
	m.Update(tea.MouseMsg{X: diffRect.x + diffRect.w - 1, Y: diffRect.y + diffRect.h - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	if m.stage.offset == 0 {
		t.Fatal("minimap drag motion did not scrub diff offset")
	}
}
