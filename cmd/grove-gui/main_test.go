package main

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/updater"
)

func TestTrayIcon(t *testing.T) {
	decoded, err := png.Decode(bytes.NewReader(trayIcon()))
	if err != nil {
		t.Fatal(err)
	}
	icon, ok := decoded.(*image.NRGBA)
	if !ok || icon.Bounds() != image.Rect(0, 0, 32, 32) {
		t.Fatalf("tray icon = %T %v, want 32×32 RGBA", decoded, decoded.Bounds())
	}
	for _, corner := range []image.Point{{X: 0, Y: 0}, {X: 31, Y: 0}, {X: 0, Y: 31}, {X: 31, Y: 31}} {
		if alpha := icon.NRGBAAt(corner.X, corner.Y).A; alpha != 0 {
			t.Errorf("corner %v alpha = %d, want 0", corner, alpha)
		}
	}

	// Both canopies are distinct above the trunks.
	var runs []int
	inRun := false
	for x := range 32 {
		filled := icon.NRGBAAt(x, 17).A >= 128
		if filled && !inRun {
			runs = append(runs, x)
		}
		inRun = filled
	}
	if len(runs) != 2 || icon.NRGBAAt(10, 17).A != 255 || icon.NRGBAAt(22, 17).A != 255 {
		t.Errorf("row 17 has canopy runs starting at %v, want a pine on each side", runs)
	}
	for _, peak := range []struct{ x, top int }{{10, 3}, {22, 8}} {
		y := 0
		for y < 32 && icon.NRGBAAt(peak.x, y).A < 128 {
			y++
		}
		if y != peak.top {
			t.Errorf("canopy peak at x=%d begins at y=%d, want %d", peak.x, y, peak.top)
		}
	}
	if icon.NRGBAAt(10, 24).A != 255 || icon.NRGBAAt(22, 24).A != 255 || icon.NRGBAAt(16, 24).A != 0 {
		t.Error("expected two distinct stems above the rail")
	}
	for x := 6; x <= 25; x++ {
		if icon.NRGBAAt(x, 27).A != 255 {
			t.Errorf("ground rail is interrupted at x=%d", x)
		}
	}
	hasAntialiasing := false
	for y := range 32 {
		for x := range 32 {
			pixel := icon.NRGBAAt(x, y)
			if pixel.R != 0 || pixel.G != 0 || pixel.B != 0 {
				t.Fatalf("pixel (%d,%d) = %v, want black", x, y, pixel)
			}
			hasAntialiasing = hasAntialiasing || (pixel.A > 0 && pixel.A < 255)
		}
	}
	if !hasAntialiasing {
		t.Error("tray icon lacks antialiased edges")
	}
}

func TestGroveMenu(t *testing.T) {
	var fetched int
	menus := groveMenu(views.WorkspaceCommands(views.NewSplitState(), func() *views.ViewModel { return &views.ViewModel{} },
		views.Actions{FetchSelected: func() { fetched++ }})).Items()
	if len(menus) != 8 || menus[0].Role != mygo.RoleAppMenu || menus[2].Role != mygo.RoleEditMenu || menus[6].Role != mygo.RoleWindowMenu {
		t.Fatalf("unexpected native menu order: %v", menus)
	}
	seen := make(map[string]string)
	for _, group := range []struct {
		index int
		label string
		items string
	}{
		{1, "File", "Refresh Repository|Refresh All Repositories|—|New Worktree…|—|Open in Editor|Open in External Git GUI|Open in Terminal|Reveal in Finder|—|Close Window"},
		{3, "View", "Local Changes|All Commits|Show HEAD|—|Toggle Workspace Tree|Toggle Repo Navigator|—|Toggle Side-by-Side Diff|Toggle File Tree / Flat|—|Command Palette…|Search Commits / SHA|Search Repositories|Filter Branches|—|Increase Font Size|Decrease Font Size|Reset Font Size"},
		{4, "Repository", "Fetch|Pull|Push|—|Fetch All Repositories|Pull All Repositories (FF)|—|Stash Changes…|Commit Message|Stage / Unstage Selected File|Stage All|Unstage All|Discard Selected File|Commit|Commit & Push|—|Create MR / PR|—|Git LFS…|Health Inspection…"},
		{5, "Branch", "New Branch…|Create Tag…|—|Push All Tags"},
		{7, "Help", "Keyboard Shortcuts|—|Star Grove on GitHub"},
	} {
		menu := menus[group.index]
		if got := menuLabels(menu.Submenu); menu.Label != group.label || got != group.items {
			t.Errorf("%s menu items = %q, want %q", group.label, got, group.items)
		}
		for _, item := range menu.Submenu {
			if item.Type == mygo.MenuItemSeparator || item.Role == mygo.RoleClose {
				continue
			}
			if item.Click == nil {
				t.Errorf("missing native action for %q", item.Label)
			}
			if key := item.Accelerator; key != "" {
				if prior := seen[key]; prior != "" {
					t.Errorf("native shortcut %q shared by %q and %q", key, prior, item.Label)
				}
				seen[key] = item.Label
			}
		}
	}
	for key, label := range map[string]string{
		"CmdOrCtrl+1":             "Local Changes",
		"CmdOrCtrl+2":             "All Commits",
		"CmdOrCtrl+0":             "Show HEAD",
		"CmdOrCtrl+R":             "Refresh Repository",
		"Shift+CmdOrCtrl+R":       "Refresh All Repositories",
		"CmdOrCtrl+K":             "Command Palette…",
		"CmdOrCtrl+P":             "Search Repositories",
		"CmdOrCtrl+B":             "Filter Branches",
		"CmdOrCtrl+F":             "Search Commits / SHA",
		"CmdOrCtrl+D":             "Toggle Side-by-Side Diff",
		"CmdOrCtrl+=":             "Increase Font Size",
		"CmdOrCtrl+-":             "Decrease Font Size",
		"Alt+CmdOrCtrl+0":         "Reset Font Size",
		"Shift+CmdOrCtrl+F":       "Fetch",
		"Alt+Shift+CmdOrCtrl+F":   "Fetch All Repositories",
		"Shift+CmdOrCtrl+L":       "Pull",
		"Alt+Shift+CmdOrCtrl+L":   "Pull All Repositories (FF)",
		"Shift+CmdOrCtrl+P":       "Push",
		"Shift+CmdOrCtrl+H":       "Stash Changes…",
		"Shift+CmdOrCtrl+B":       "New Branch…",
		"Shift+CmdOrCtrl+G":       "Create Tag…",
		"Shift+CmdOrCtrl+M":       "Create MR / PR",
		"Shift+CmdOrCtrl+E":       "Health Inspection…",
		"Shift+CmdOrCtrl+O":       "Open in Editor",
		"Ctrl+CmdOrCtrl+O":        "Reveal in Finder",
		"Ctrl+CmdOrCtrl+T":        "Open in Terminal",
		"CmdOrCtrl+S":             "Stage / Unstage Selected File",
		"Alt+Shift+CmdOrCtrl+S":   "Stage All",
		"Shift+CmdOrCtrl+U":       "Unstage All",
		"Shift+CmdOrCtrl+D":       "Discard Selected File",
		"CmdOrCtrl+Enter":         "Commit",
		"Shift+CmdOrCtrl+Enter":   "Commit & Push",
		"Shift+CmdOrCtrl+C":       "Commit Message",
		"CmdOrCtrl+/":             "Keyboard Shortcuts",
	} {
		if seen[key] != label {
			t.Errorf("native shortcut %q = %q, want %q", key, seen[key], label)
		}
	}
	viewAccel := make(map[string]string)
	for _, item := range menus[3].Submenu {
		if item.Type != mygo.MenuItemSeparator {
			viewAccel[item.Label] = item.Accelerator
		}
	}
	for _, unbound := range []string{"Toggle Workspace Tree", "Toggle Repo Navigator", "Toggle File Tree / Flat"} {
		if acc, ok := viewAccel[unbound]; !ok || acc != "" {
			t.Errorf("View menu item %q = (%q, present=%t), want present with empty accelerator", unbound, acc, ok)
		}
	}
	app := menus[0].Submenu
	if len(app) != 12 || app[0].Role != mygo.RoleAbout || app[2].Label != "Settings…" ||
		app[2].Accelerator != "CmdOrCtrl+," || app[3].Label != "Check for Updates…" ||
		app[5].Role != mygo.RoleServices ||
		app[7].Role != mygo.RoleHide || app[8].Role != mygo.RoleHideOthers || app[9].Role != mygo.RoleUnhide || app[11].Role != mygo.RoleQuit {
		t.Fatalf("unexpected Grove menu items: %s", menuLabels(app))
	}
	if prior := seen[app[2].Accelerator]; prior != "" {
		t.Errorf("App Settings shortcut %q duplicates %q", app[2].Accelerator, prior)
	}

	// App menu label switches to Restart to Update (vX.Y.Z)… when StatusReadyToRestart.
	var restartCalled int
	readyVM := &views.ViewModel{
		Update: views.UpdateState{
			Snapshot: updater.Snapshot{
				Status:    updater.StatusReadyToRestart,
				Available: &updater.AvailableUpdate{Version: "0.9.0"},
			},
		},
	}
	readyMenus := groveMenu(views.WorkspaceCommands(views.NewSplitState(), func() *views.ViewModel { return readyVM },
		views.Actions{RequestRestartToUpdate: func() { restartCalled++ }})).Items()
	if got := readyMenus[0].Submenu[3].Label; got != "Restart to Update (v0.9.0)…" {
		t.Fatalf("ready App menu update label = %q, want Restart to Update (v0.9.0)…", got)
	}
	readyMenus[0].Submenu[3].Click(readyMenus[0].Submenu[3], nil)
	if restartCalled != 1 {
		t.Fatalf("ready App menu update click called RequestRestartToUpdate %d times, want 1", restartCalled)
	}
	fetch := menus[4].Submenu[0]
	fetch.Click(fetch, &mygo.Window{})
	if fetched != 1 {
		t.Fatalf("native Fetch called its action %d times", fetched)
	}

	// Custom overrides and explicit unbinds flow directly into native menu accelerators.
	cfg := config.Default()
	cfg.Shortcuts = map[string]string{
		views.CmdToggleWorkspaceTree: "Alt+CmdOrCtrl+1",
		views.CmdFetch:               "",
	}
	customMenus := groveMenu(views.WorkspaceCommands(views.NewSplitState(), func() *views.ViewModel {
		return &views.ViewModel{Config: cfg}
	}, views.Actions{})).Items()
	if got := customMenus[3].Submenu[4].Accelerator; customMenus[3].Submenu[4].Label != "Toggle Workspace Tree" || got != "Alt+CmdOrCtrl+1" {
		t.Errorf("custom Toggle Workspace Tree = (%q, %q)", customMenus[3].Submenu[4].Label, got)
	}
	if got := customMenus[4].Submenu[0].Accelerator; customMenus[4].Submenu[0].Label != "Fetch" || got != "" {
		t.Errorf("unbound Fetch = (%q, %q)", customMenus[4].Submenu[0].Label, got)
	}
}

func TestGroveMenuConfiguredAppLabels(t *testing.T) {
	cfg := config.Default()
	cfg.External.Editor, cfg.External.GitGUI, cfg.External.Terminal = "Antigravity IDE", "Tower", "Ghostty"
	vm := &views.ViewModel{Config: cfg}
	menu := groveMenu(views.WorkspaceCommands(views.NewSplitState(), func() *views.ViewModel { return vm }, views.Actions{}))
	got := menuLabels(menu.Items()[1].Submenu)
	if !strings.Contains(got, "Open in Antigravity IDE|Open in Tower|Open in Ghostty") {
		t.Fatalf("native File menu = %q", got)
	}
}

func TestGroveTrayMenu(t *testing.T) {
	for _, tc := range []struct {
		total, dirty   int
		summary, title string
	}{
		{0, 0, "No repositories", ""},
		{1, 0, "1 repository · All clean", ""},
		{25, 0, "25 repositories · All clean", ""},
		{25, 3, "25 repositories · 3 dirty", "3"},
	} {
		var calls []string
		mark := func(label string) func() { return func() { calls = append(calls, label) } }
		items := groveTrayMenu(tc.total, tc.dirty, mark("open"), mark("settings"), mark("quit"), views.Actions{
			BatchFetch:      func(group string) { mark("fetch:" + group)() },
			BatchPullFF:     func(group string) { mark("pull:" + group)() },
			RefreshAll:      mark("refresh"),
			CheckForUpdates: mark("check-updates"),
		}, "").Items()
		want := "Open Grove|" + tc.summary + "|—|Fetch All|Pull All (FF)|Refresh All|—|Check for Updates…|Settings…|Quit Grove"
		if got := menuLabels(items); got != want {
			t.Fatalf("tray menu = %q, want %q", got, want)
		}
		if title := groveTrayTitle(tc.dirty); !items[1].Disabled || title != tc.title {
			t.Errorf("tray summary disabled=%t, title=%q, want %q", items[1].Disabled, title, tc.title)
		}
		keys := []string{"Alt+CmdOrCtrl+G", "Alt+Shift+CmdOrCtrl+F", "Alt+Shift+CmdOrCtrl+L", "Shift+CmdOrCtrl+R", "", "CmdOrCtrl+,", "CmdOrCtrl+Q"}
		for i, index := range []int{0, 3, 4, 5, 7, 8, 9} {
			item := items[index]
			if item.Click == nil || item.Accelerator != keys[i] {
				t.Fatalf("tray item %q shortcut = %q, want %q", item.Label, item.Accelerator, keys[i])
			}
			item.Click(item, nil)
		}
		if got := strings.Join(calls, " "); got != "open fetch: pull: refresh open check-updates settings quit" {
			t.Errorf("tray actions = %q", got)
		}
	}

	// Ready-to-restart label switches tray menu item and invokes RequestRestartToUpdate.
	var trayRestart int
	readyTray := groveTrayMenu(1, 0, nil, nil, nil, views.Actions{
		RequestRestartToUpdate: func() { trayRestart++ },
	}, "Restart to Update (v0.9.0)…").Items()
	if readyTray[7].Label != "Restart to Update (v0.9.0)…" {
		t.Fatalf("ready tray update label = %q", readyTray[7].Label)
	}
	readyTray[7].Click(readyTray[7], nil)
	if trayRestart != 1 {
		t.Fatalf("ready tray update click called RequestRestartToUpdate %d times", trayRestart)
	}

	// Custom overrides and explicit unbinds propagate to the tray menu while Quit stays fixed.
	resolved := views.ResolveShortcuts(map[string]string{
		views.CmdGlobalToggleWindow: "Ctrl+Alt+G",
		views.CmdFetchAll:           "",
		views.CmdPullAll:            "Alt+CmdOrCtrl+L",
		views.CmdRefreshAll:         "F5",
		views.CmdSettings:           "",
	})
	custom := groveTrayMenu(2, 1, nil, nil, nil, views.Actions{}, "", resolved).Items()
	wantCustom := []string{"Ctrl+Alt+G", "", "Alt+CmdOrCtrl+L", "F5", "", "", "CmdOrCtrl+Q"}
	for i, index := range []int{0, 3, 4, 5, 7, 8, 9} {
		if got := custom[index].Accelerator; got != wantCustom[i] {
			t.Errorf("custom tray item %q shortcut = %q, want %q", custom[index].Label, got, wantCustom[i])
		}
	}
}

func menuLabels(items []*mygo.MenuItem) string {
	labels := make([]string, len(items))
	for i, item := range items {
		labels[i] = item.Label
		if item.Type == mygo.MenuItemSeparator {
			labels[i] = "—"
		}
	}
	return strings.Join(labels, "|")
}

func findMenuItemByAccel(items []*mygo.MenuItem, accel string) *mygo.MenuItem {
	for _, item := range items {
		if item.Accelerator == accel {
			return item
		}
		if found := findMenuItemByAccel(item.Submenu, accel); found != nil {
			return found
		}
	}
	return nil
}

func TestGroveMenuCmdSSavesSettingsWhenOpen(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/workspace"}
	vm := views.ViewModel{
		Config:               cfg,
		MiddleTab:            views.TabChanges,
		SelectedWorktreePath: "/tmp/workspace/app",
		SelectedFilePath:     "main.go",
		SelectedFileStaged:   false,
		Changes:              []model.FileChange{{Path: "main.go", Status: "M", Staged: false}},
		SettingsOpen:         true,
		SettingsTab:          views.SettingsToolsDiff,
	}
	snapshot := ui.NewSignal(&vm)
	var (
		savedCount int
		savedTab   views.SettingsTab
		savedLines int
		staged     int
		fetched    int
	)
	act := views.Actions{
		SaveConfig: func(next config.Config, tab views.SettingsTab, _ bool) error {
			savedCount++
			savedTab = tab
			savedLines = next.Diff.MaxFileLines
			return nil
		},
		StageFile:     func(string) { staged++ },
		FetchSelected: func() { fetched++ },
	}
	splits := views.NewSplitState()
	tester := ui.NewTester(func() {
		views.LiveRoot(snapshot, act, splits)
	}, 1100, 760)
	tester.Frame()

	// Expand Large-file safeguards and edit a field on Workflow & Diff so the draft is dirty.
	panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
	if !ok {
		t.Fatal("Settings dialog not rendered")
	}
	tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 200)
	if err := tester.Click("Large-file safeguards"); err != nil {
		t.Fatal(err)
	}
	tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 300)
	if err := tester.Click("Large Diff Line Limit"); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("4321")
	tester.Frame()

	// Native menu CmdOrCtrl+S (default Stage / Unstage Selected File) must save Settings instead of staging.
	menu := groveMenu(views.WorkspaceCommands(splits, snapshot.Get, act))
	cmdS := findMenuItemByAccel(menu.Items(), "CmdOrCtrl+S")
	if cmdS == nil || cmdS.Label != "Stage / Unstage Selected File" {
		t.Fatalf("default CmdOrCtrl+S menu item = %+v", cmdS)
	}
	cmdS.Click(cmdS, &mygo.Window{})
	if savedCount != 1 || savedTab != views.SettingsToolsDiff || savedLines != 4321 || staged != 0 {
		t.Fatalf("Cmd+S menu click with Settings open: saved=%d tab=%v lines=%d staged=%d", savedCount, savedTab, savedLines, staged)
	}

	// Rebinding CmdOrCtrl+S to another command (Fetch) must still save Settings instead of running Fetch.
	rebound := *snapshot.Peek()
	reboundCfg := rebound.Config.Clone()
	reboundCfg.Shortcuts = map[string]string{
		views.CmdStageToggleFile: "",
		views.CmdFetch:           "CmdOrCtrl+S",
	}
	rebound.Config = &reboundCfg
	snapshot.Set(&rebound)
	tester.Frame()

	reboundMenu := groveMenu(views.WorkspaceCommands(splits, snapshot.Get, act))
	fetchCmdS := findMenuItemByAccel(reboundMenu.Items(), "CmdOrCtrl+S")
	if fetchCmdS == nil || fetchCmdS.Label != "Fetch" {
		t.Fatalf("rebound CmdOrCtrl+S menu item = %+v", fetchCmdS)
	}
	fetchCmdS.Click(fetchCmdS, &mygo.Window{})
	if savedCount != 2 || fetched != 0 {
		t.Fatalf("rebound Cmd+S menu click with Settings open: saved=%d fetched=%d", savedCount, fetched)
	}
}

func TestThemeSourceForAppearance(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want mygo.ThemeSource
	}{
		{"dark", mygo.ThemeDark},
		{"light", mygo.ThemeLight},
		{"system", mygo.ThemeSystem},
		{"", mygo.ThemeSystem},
		{"unknown", mygo.ThemeSystem},
	} {
		if got := themeSourceForAppearance(tc.mode); got != tc.want {
			t.Errorf("themeSourceForAppearance(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func BenchmarkResolveShortcutsFor(b *testing.B) {
	defaultVM := &views.ViewModel{Config: config.Default()}
	customCfg := config.Default()
	customCfg.Shortcuts = map[string]string{
		views.CmdToggleFileTree: "F5",
		views.CmdPull:           "",
	}
	customVM := &views.ViewModel{Config: customCfg, ShortcutsRevision: 1}
	customNoRevVM := &views.ViewModel{Config: customCfg}

	b.Run("default", func(b *testing.B) {
		b.ReportAllocs()
		var sig string
		for range b.N {
			sig = views.ResolveShortcutsFor(defaultVM).Signature()
		}
		_ = sig
	})
	b.Run("custom_revision_fastpath", func(b *testing.B) {
		b.ReportAllocs()
		var sig string
		for range b.N {
			sig = views.ResolveShortcutsFor(customVM).Signature()
		}
		_ = sig
	})
	b.Run("custom_no_revision", func(b *testing.B) {
		b.ReportAllocs()
		var sig string
		for range b.N {
			sig = views.ResolveShortcutsFor(customNoRevVM).Signature()
		}
		_ = sig
	})
}
