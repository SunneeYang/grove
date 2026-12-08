package main

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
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
		{1, "File", "Refresh All Repositories|Refresh Repository|—|New Worktree…|—|Open in Editor|Open in External Git GUI|Open in Terminal|Reveal in Finder|—|Close Window"},
		{3, "View", "Local Changes|All Commits|—|Toggle Workspace Tree|Toggle Repo Navigator|—|Toggle Side-by-Side Diff|Toggle File Tree / Flat|—|Search Commits / SHA|Search Repositories|Filter Branches|—|Increase Font Size|Decrease Font Size|Reset Font Size"},
		{4, "Repository", "Fetch|Pull|Push|—|Fetch All Repositories|Pull All Repositories (FF)|—|Stash Changes…|Stage All|Unstage All|Commit|—|Create MR / PR|—|Git LFS…|Health Inspection…"},
		{5, "Branch", "New Branch…|Create Tag…|—|Push All Tags"},
		{7, "Help", "Keyboard Shortcuts"},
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
		"CmdOrCtrl+F": "Search Commits / SHA", "CmdOrCtrl+K": "Search Repositories",
		"CmdOrCtrl+Enter": "Commit", "Shift+CmdOrCtrl+A": "Stage All", "Shift+CmdOrCtrl+U": "Unstage All",
		"CmdOrCtrl+R": "Refresh All Repositories", "Shift+CmdOrCtrl+R": "Refresh Repository",
		"CmdOrCtrl+/": "Keyboard Shortcuts", "Shift+CmdOrCtrl+F": "Fetch",
		"Alt+Shift+CmdOrCtrl+F": "Fetch All Repositories", "Alt+Shift+CmdOrCtrl+P": "Pull All Repositories (FF)",
	} {
		if seen[key] != label {
			t.Errorf("native shortcut %q = %q, want %q", key, seen[key], label)
		}
	}
	app := menus[0].Submenu
	if len(app) != 11 || app[0].Role != mygo.RoleAbout || app[2].Label != "Settings…" ||
		app[2].Accelerator != "CmdOrCtrl+," || app[4].Role != mygo.RoleServices ||
		app[6].Role != mygo.RoleHide || app[7].Role != mygo.RoleHideOthers || app[8].Role != mygo.RoleUnhide || app[10].Role != mygo.RoleQuit {
		t.Fatalf("unexpected Grove menu items: %s", menuLabels(app))
	}
	fetch := menus[4].Submenu[0]
	fetch.Click(fetch, &mygo.Window{})
	if fetched != 1 {
		t.Fatalf("native Fetch called its action %d times", fetched)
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
			BatchFetch:  func(group string) { mark("fetch:" + group)() },
			BatchPullFF: func(group string) { mark("pull:" + group)() },
			RefreshAll:  mark("refresh"),
		}).Items()
		want := "Open Grove|" + tc.summary + "|—|Fetch All|Pull All (FF)|Refresh All|—|Settings…|Quit Grove"
		if got := menuLabels(items); got != want {
			t.Fatalf("tray menu = %q, want %q", got, want)
		}
		if title := groveTrayTitle(tc.dirty); !items[1].Disabled || title != tc.title {
			t.Errorf("tray summary disabled=%t, title=%q, want %q", items[1].Disabled, title, tc.title)
		}
		keys := []string{"Shift+CmdOrCtrl+G", "Alt+Shift+CmdOrCtrl+F", "Alt+Shift+CmdOrCtrl+P", "CmdOrCtrl+R", "CmdOrCtrl+,", "CmdOrCtrl+Q"}
		for i, index := range []int{0, 3, 4, 5, 7, 8} {
			item := items[index]
			if item.Click == nil || item.Accelerator != keys[i] {
				t.Fatalf("tray item %q shortcut = %q, want %q", item.Label, item.Accelerator, keys[i])
			}
			item.Click(item, nil)
		}
		if got := strings.Join(calls, " "); got != "open fetch: pull: refresh settings quit" {
			t.Errorf("tray actions = %q", got)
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
