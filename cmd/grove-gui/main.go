package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
)

func main() {
	if handled, code := gitexec.RunAskPassHelper(os.Args[1:], os.Getenv, os.Stdout); handled {
		os.Exit(code)
	}
	cfgPath := flag.String("config", "", "path to the Grove configuration file")
	flag.Parse()
	if err := runApp(*cfgPath); err != nil {
		log.Fatal(err)
	}
}

func loadGUIConfig(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	resolved := path
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		resolved = home + filepath.FromSlash(path[1:])
	}
	if _, err := os.Stat(resolved); os.IsNotExist(err) {
		cfg.Roots = nil
	} else if err != nil {
		return nil, err
	}
	return cfg, nil
}

func runApp(cfgPath string) error {
	var err error
	if cfgPath == "" {
		cfgPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	cfg, err := loadGUIConfig(cfgPath)
	if err != nil {
		return err
	}
	bus := eventbus.New()
	redraw := make(chan struct{}, 1)
	notify := func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	controller := newControllerWithServices(cfg, bus, app.NewServices(cfg, bus), cfgPath, notify, nil)
	defer controller.Close()
	// Set app identity before StartUpdater reads mygo.Updater.RolledBack() so user-data paths match.
	mygo.App.SetName("Grove")
	mygo.App.SetVersion(buildinfo.NormalizedVersion())
	controller.StartUpdater(newMygoUpdateBackend())
	removeNet := mygo.Network.OnChanged(func(ns mygo.NetworkStatus) {
		controller.OnUpdateNetworkChanged(ns.Online, ns.Metered)
	})
	defer removeNet()
	if askPass, apErr := gitexec.NewAskPassServer(controller.HandleAskPass); apErr != nil {
		log.Printf("Grove askpass server: %v", apErr)
	} else {
		defer askPass.Close()
		controller.SetAskPass(askPass)
	}
	// MyGo can exit after OnQuit. Only wait for config writes on its UI thread.
	removeQuit := mygo.App.OnQuit(func() {
		controller.mu.Lock()
		controller.flushSettingsLocked()
		controller.mu.Unlock()
	})
	defer removeQuit()
	actions := controller.Actions()
	initial := controller.RenderSnapshot()
	snapshot := ui.NewSignal(&initial)
	// Keep the sidebar and workspace dividers independent of snapshot redraws.
	splits := views.NewSplitStateFor(cfg.UI)

	mygo.App.WhenReady(func() {
		// Seed initial network state on the main thread outside controller mutex
		// so automatic update checks read cached metered state atomically.
		ns := mygo.Network.Status()
		controller.SeedUpdateNetworkStatus(ns.Online, ns.Metered)

		updateTheme := func() {
			if mygo.Theme.Source() == mygo.ThemeSystem {
				controller.setSystemAppearance(mygo.Theme.IsDark())
			}
		}
		updateTheme()
		current := controller.RenderSnapshot()
		shownAppearanceMode := current.AppearanceMode
		mygo.Theme.SetSource(themeSourceForAppearance(shownAppearanceMode))
		snapshot.Set(&current)
		mygo.Theme.OnUpdated(updateTheme)

		var window *mygo.Window
		picking := false
		actions.PickWorkspaceFolders = func(onPicked func([]string)) {
			parent := window
			if parent == nil || picking {
				return
			}
			picking = true
			go func() {
				paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent: parent, Title: "Choose Workspace Folders", ButtonLabel: "Select",
					Directory: true, Multiple: true, CreateDirectories: true,
				})
				mygo.RunOnMain(func() {
					picking = false
					if err != nil {
						log.Printf("Grove workspace folder picker: %v", err)
					} else if len(paths) != 0 {
						onPicked(paths)
					}
				})
			}()
		}
		var showWindow func()
		toggleWindow := func() {
			if window != nil && window.IsVisible() && window.IsFocused() {
				window.Hide()
				return
			}
			showWindow()
		}
		var (
			globalHotkeyDesired    string
			globalHotkeyRegistered string
			globalHotkeyPaused     bool
		)
		syncGlobalHotkey := func() {
			want := globalHotkeyDesired
			if globalHotkeyPaused {
				want = ""
			}
			if want == globalHotkeyRegistered {
				if want == "" && !globalHotkeyPaused {
					controller.SetGlobalHotkeyError("")
				}
				return
			}
			if globalHotkeyRegistered != "" {
				mygo.GlobalShortcut.Unregister(globalHotkeyRegistered)
				globalHotkeyRegistered = ""
			}
			if want == "" {
				if !globalHotkeyPaused {
					controller.SetGlobalHotkeyError("")
				}
				return
			}
			if err := mygo.GlobalShortcut.Register(want, toggleWindow); err != nil {
				log.Printf("Grove global hotkey %q: %v", want, err)
				controller.SetGlobalHotkeyError(err.Error())
				return
			}
			globalHotkeyRegistered = want
			controller.SetGlobalHotkeyError("")
		}
		actions.PauseGlobalHotkey = func(paused bool) {
			if globalHotkeyPaused == paused {
				return
			}
			globalHotkeyPaused = paused
			if paused {
				syncGlobalHotkey()
				return
			}
			// Defer re-sync so ShortcutRecorder's batched SetShortcut updates controller state first.
			mygo.RunOnMain(func() {
				if globalHotkeyPaused {
					return
				}
				globalHotkeyDesired = views.ResolveShortcutsFor(controller.shortcutState()).Accelerator(views.CmdGlobalToggleWindow)
				syncGlobalHotkey()
			})
		}
		showWindow = func() {
			if window == nil {
				window = mygo.NewWindow(mygo.WindowOptions{
					Title: "Grove", Width: theme.DefaultWindowWidth, Height: theme.DefaultWindowHeight,
					MinWidth: theme.MinWindowWidth, MinHeight: theme.MinWindowHeight,
					Hidden: true, StateKey: "grove-main",
					TitleBarStyle: mygo.TitleBarHiddenInset, TitleBarHeight: int(theme.ToolbarHeight),
					BackgroundColor: "light-dark(#f2f3f5, #111215)",
					Vibrancy:        mygo.VibrancySidebar,
					VibrancyTint:    "light-dark(rgba(242, 243, 245, 0.22), rgba(24, 26, 31, 0.28))",
					Content: ui.View(func() {
						views.WorkspaceShortcutsFor(splits, snapshot.Get, controller.shortcutState, actions)
						views.LiveRoot(snapshot, actions, splits)
					}),
				})
				window.OnFocus(controller.OnWindowFocus)
				window.OnClosed(func() { window = nil })
			}
			window.Show()
			window.Focus()
		}
		setMenu := func() {
			commands := views.WorkspaceCommands(splits, controller.shortcutState, actions)
			for i, command := range commands {
				if command.Menu == "App" || command.Menu == "Help" {
					commands[i].Run = func() {
						if window == nil || !window.IsVisible() {
							showWindow()
						}
						command.Run()
					}
				}
			}
			mygo.App.SetMenu(groveMenu(commands))
		}
		shownExternalLabels := current.ExternalMenuLabels()
		shownUpdateLabel := current.UpdateMenuLabel()
		shownShortcutsRev := current.ShortcutsRevision
		shownResolved := views.ResolveShortcutsFor(&current)
		shownShortcutSig := shownResolved.Signature()
		setMenu()
		showWindow()
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				showWindow()
			}
		})

		openSettings := func() {
			showWindow()
			actions.OpenSettings(views.SettingsHosts)
		}
		tray, trayErr := mygo.NewTray(mygo.TrayOptions{
			ID: "grove", Icon: trayIcon(), IconIsTemplate: true,
			Title: "", ToolTip: "Grove repositories",
		})
		shownTotal, shownCount := current.TotalRepos, current.DirtyRepos
		trayMenuDirty := false
		if trayErr != nil {
			log.Printf("Grove menu bar item: %v", trayErr)
		} else {
			tray.SetTitle(groveTrayTitle(shownCount))
			tray.SetMenu(groveTrayMenu(shownTotal, shownCount, showWindow, openSettings, mygo.App.Quit, actions, shownUpdateLabel, shownResolved))
		}
		globalHotkeyDesired = shownResolved.Accelerator(views.CmdGlobalToggleWindow)
		syncGlobalHotkey()
		if trayErr == nil || globalHotkeyRegistered != "" {
			mygo.App.OnWindowAllClosed(func() {})
		}

		go func(ctx context.Context) {
			for {
				select {
				case <-ctx.Done():
					return
				case <-redraw:
					current := controller.RenderSnapshot()
					mygo.RunOnMain(func() {
						snapshot.Set(&current)
						if current.AppearanceMode != shownAppearanceMode {
							shownAppearanceMode = current.AppearanceMode
							source := themeSourceForAppearance(shownAppearanceMode)
							mygo.Theme.SetSource(source)
							if source == mygo.ThemeSystem {
								updateTheme()
							}
						}
						labels := current.ExternalMenuLabels()
						updateLabel := current.UpdateMenuLabel()
						shortcutsChanged := false
						if current.ShortcutsRevision != shownShortcutsRev {
							shownShortcutsRev = current.ShortcutsRevision
							resolved := views.ResolveShortcutsFor(&current)
							if sig := resolved.Signature(); sig != shownShortcutSig {
								shownResolved = resolved
								shownShortcutSig = sig
								shortcutsChanged = true
							}
							if wantHotkey := resolved.Accelerator(views.CmdGlobalToggleWindow); wantHotkey != globalHotkeyDesired {
								globalHotkeyDesired = wantHotkey
								syncGlobalHotkey()
							}
						}
						updateLabelChanged := updateLabel != shownUpdateLabel
						if labels != shownExternalLabels || updateLabelChanged || shortcutsChanged {
							shownExternalLabels = labels
							shownUpdateLabel = updateLabel
							setMenu()
						}
						if shortcutsChanged || updateLabelChanged {
							trayMenuDirty = true
						}
						total, count := current.TotalRepos, current.DirtyRepos
						if tray != nil && !current.Scanning && (total != shownTotal || count != shownCount || trayMenuDirty) {
							if count != shownCount {
								tray.SetTitle(groveTrayTitle(count))
							}
							tray.SetMenu(groveTrayMenu(total, count, showWindow, openSettings, mygo.App.Quit, actions, shownUpdateLabel, shownResolved))
							shownTotal, shownCount = total, count
							trayMenuDirty = false
						}
					})
				}
			}
		}(controller.ctx)
		if !current.OnboardingOpen {
			actions.RefreshAll()
		}
	})
	return mygo.App.Run()
}

func themeSourceForAppearance(mode string) mygo.ThemeSource {
	switch mode {
	case "dark":
		return mygo.ThemeDark
	case "light":
		return mygo.ThemeLight
	default:
		return mygo.ThemeSystem
	}
}

func groveMenu(commands []views.WorkspaceCommand) *mygo.Menu {
	items := func(group string) []*mygo.MenuItem {
		var menu []*mygo.MenuItem
		for _, command := range commands {
			if command.Menu == group {
				if command.Label == "" {
					menu = append(menu, mygo.Separator())
					continue
				}
				menu = append(menu, &mygo.MenuItem{Label: command.Label, Accelerator: command.Accelerator(),
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if win != nil || command.Menu == "App" || command.Menu == "Help" {
							command.Run()
						}
					}})
			}
		}
		return menu
	}
	fileMenu := append(items("File"), mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleClose, Label: "Close Window"})
	if runtime.GOOS != "darwin" {
		var appFileItems, helpUpdateItems []*mygo.MenuItem
		for _, command := range commands {
			if command.Menu != "App" || command.Label == "" {
				continue
			}
			cmd := command
			entry := &mygo.MenuItem{Label: cmd.Label, Accelerator: cmd.Accelerator(),
				Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
					cmd.Run()
				}}
			if cmd.ID == views.CmdCheckForUpdates {
				helpUpdateItems = append(helpUpdateItems, entry)
			} else {
				appFileItems = append(appFileItems, entry)
			}
		}
		if len(appFileItems) > 0 {
			fileMenu = append(fileMenu, mygo.Separator())
			fileMenu = append(fileMenu, appFileItems...)
		}
		fileMenu = append(fileMenu, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit})
		starItem := &mygo.MenuItem{
			Label: "Star Grove on GitHub",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				go func() { _ = mygo.Shell.OpenExternal("https://github.com/SunneeYang/grove") }()
			},
		}
		helpMenu := append(items("Help"), helpUpdateItems...)
		helpMenu = append(helpMenu, mygo.Separator(), starItem, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleAbout})
		return mygo.NewMenu([]*mygo.MenuItem{
			{Label: "File", Submenu: fileMenu},
			{Role: mygo.RoleEditMenu},
			{Label: "View", Submenu: items("View")},
			{Label: "Repository", Submenu: items("Repository")},
			{Label: "Branch", Submenu: items("Branch")},
			{Role: mygo.RoleHelp, Label: "Help", Submenu: helpMenu},
		})
	}
	appMenu := append([]*mygo.MenuItem{{Role: mygo.RoleAbout}, mygo.Separator()}, items("App")...)
	appMenu = append(appMenu, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleServices}, mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleHide}, &mygo.MenuItem{Role: mygo.RoleHideOthers}, &mygo.MenuItem{Role: mygo.RoleUnhide},
		mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit})
	helpMenu := append(items("Help"), mygo.Separator(), &mygo.MenuItem{
		Label: "Star Grove on GitHub",
		Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			go func() { _ = mygo.Shell.OpenExternal("https://github.com/SunneeYang/grove") }()
		},
	})
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: appMenu},
		{Label: "File", Submenu: fileMenu},
		{Role: mygo.RoleEditMenu},
		{Label: "View", Submenu: items("View")},
		{Label: "Repository", Submenu: items("Repository")},
		{Label: "Branch", Submenu: items("Branch")},
		{Role: mygo.RoleWindowMenu},
		{Role: mygo.RoleHelp, Label: "Help", Submenu: helpMenu},
	})
}

func groveTrayTitle(dirty int) string {
	if dirty == 0 {
		return ""
	}
	return strconv.FormatInt(int64(dirty), 10)
}

func groveTrayMenu(total, dirty int, showWindow, openSettings, quit func(), act views.Actions, updateLabel string, shortcuts ...views.ResolvedShortcuts) *mygo.Menu {
	var resolved views.ResolvedShortcuts
	if len(shortcuts) > 0 {
		resolved = shortcuts[0]
	} else {
		resolved = views.ResolveShortcuts(nil)
	}
	if updateLabel == "" {
		updateLabel = "Check for Updates…"
	}
	summary := "No repositories"
	if total > 0 {
		state := "All clean"
		if dirty > 0 {
			state = fmt.Sprintf("%d dirty", dirty)
		}
		if total == 1 {
			summary = "1 repository · " + state
		} else {
			summary = fmt.Sprintf("%d repositories · %s", total, state)
		}
	}
	item := func(label, key string, run func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) {
			if run != nil {
				run()
			}
		}}
	}
	onUpdate := func() {
		if showWindow != nil {
			showWindow()
		}
		if strings.HasPrefix(updateLabel, "Restart to Update") {
			if act.RequestRestartToUpdate != nil {
				act.RequestRestartToUpdate()
			}
			return
		}
		if act.CheckForUpdates != nil {
			act.CheckForUpdates()
		}
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		item("Open Grove", resolved.Accelerator(views.CmdGlobalToggleWindow), showWindow),
		{Label: summary, Disabled: true},
		mygo.Separator(),
		item("Fetch All", resolved.Accelerator(views.CmdFetchAll), func() {
			if act.BatchFetch != nil {
				act.BatchFetch("")
			}
		}),
		item("Pull All (FF)", resolved.Accelerator(views.CmdPullAll), func() {
			if act.BatchPullFF != nil {
				act.BatchPullFF("")
			}
		}),
		item("Refresh All", resolved.Accelerator(views.CmdRefreshAll), act.RefreshAll),
		mygo.Separator(),
		item(updateLabel, resolved.Accelerator(views.CmdCheckForUpdates), onUpdate),
		item("Settings…", resolved.Accelerator(views.CmdSettings), openSettings),
		item("Quit Grove", "CmdOrCtrl+Q", quit),
	})
}

func trayIcon() []byte {
	const size, samples = 32, 4
	canopyDistance := func(x, y, center, apex, base, halfWidth float64) float64 {
		// Round the triangular core while keeping the specified apex and base bounds.
		const radius = 1.0
		x = math.Abs(x - center)
		y -= apex + radius
		width, height := halfWidth-radius, base-apex-2*radius
		if y <= height && x*height <= y*width {
			return -radius
		}
		t := min(1, max(0, (x*width+y*height)/(width*width+height*height)))
		slope := math.Hypot(x-t*width, y-t*height)
		bottom := math.Hypot(max(0, x-width), y-height)
		return min(slope, bottom) - radius
	}
	icon := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var covered int
			for sample := range samples * samples {
				px := float64(x) + (float64(sample%samples)+0.5)/samples
				py := float64(y) + (float64(sample/samples)+0.5)/samples
				const heroX, companionX, railY = 10.5, 22.5, 27.5
				hero := canopyDistance(px, py, heroX, 3, 22, 6) <= 0
				companion := canopyDistance(px, py, companionX, 8, 22, 5) <= 0
				stems := py >= 21 && py <= railY && (math.Abs(px-heroX) <= 1.5 || math.Abs(px-companionX) <= 1.25)
				rail := math.Hypot(px-min(25.75, max(6.25, px)), py-railY) <= 1.5
				if hero || companion || stems || rail {
					covered++
				}
			}
			icon.SetNRGBA(x, y, color.NRGBA{A: uint8(255 * covered / (samples * samples))})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, icon); err != nil {
		return nil
	}
	return buf.Bytes()
}
