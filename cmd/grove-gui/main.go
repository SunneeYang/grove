package main

import (
	"bytes"
	"context"
	"flag"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"strconv"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

func main() {
	cfgPath := flag.String("config", "", "path to the Grove configuration file")
	flag.Parse()
	if err := runApp(*cfgPath); err != nil {
		log.Fatal(err)
	}
}

func runApp(cfgPath string) error {
	var err error
	if cfgPath == "" {
		cfgPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	bus := eventbus.New()
	runner := gitexec.NewRunner(max(cfg.ScanConcurrency, cfg.FetchConcurrency))
	highlighter := highlight.NewDefault()
	wt := worktree.NewService(runner, cfg)

	redraw := make(chan struct{}, 1)
	notify := func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	var dirtyCount atomic.Int64
	controller := NewController(cfg, bus, workspace.NewService(runner, cfg, bus, wt), wt,
		diff.NewService(runner, cfg, highlighter), history.NewService(runner, cfg, highlighter),
		health.NewService(runner, cfg, bus), branch.NewService(runner, bus), stash.NewService(runner, cfg, highlighter), cfgPath, notify, func(count int) {
			dirtyCount.Store(int64(count))
			notify()
		}, repoFeatureServices{flow: gitflow.NewService(runner, bus), lfs: lfs.NewService(runner, bus)})
	defer controller.Close()
	// MyGo can exit after OnQuit. Only wait for config writes on its UI thread.
	removeQuit := mygo.App.OnQuit(func() {
		controller.mu.Lock()
		controller.flushSettingsLocked()
		controller.mu.Unlock()
	})
	defer removeQuit()
	actions := controller.Actions()
	initial := controller.Snapshot()
	snapshot := ui.NewSignal(&initial)
	// Keep the sidebar and workspace dividers independent of snapshot redraws.
	splits := views.NewSplitStateFor(cfg.UI)
	var tray *mygo.Tray

	mygo.App.SetName("Grove")
	mygo.App.WhenReady(func() {
		updateTheme := func() { controller.setSystemAppearance(mygo.Theme.IsDark()) }
		updateTheme()
		current := controller.Snapshot()
		snapshot.Set(&current)
		mygo.Theme.OnUpdated(updateTheme)

		var window *mygo.Window
		showWindow := func() {
			if window == nil {
				window = mygo.NewWindow(mygo.WindowOptions{
					Title: "Grove", Width: theme.DefaultWindowWidth, Height: theme.DefaultWindowHeight,
					MinWidth: theme.MinWindowWidth, MinHeight: theme.MinWindowHeight,
					Hidden: true, StateKey: "grove-main", TitleBarStyle: mygo.TitleBarHidden,
					BackgroundColor: "light-dark(#f2f2ef, #141517)",
					Content: ui.View(func() {
						views.WorkspaceShortcuts(splits, controller.shortcutState, actions)
						views.LiveRoot(snapshot, actions, splits)
					}),
				})
				window.OnFocus(controller.OnWindowFocus)
				window.OnClosed(func() { window = nil })
			}
			window.Show()
			window.Focus()
		}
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
		toggleWindow := func() {
			if window != nil && window.IsVisible() && window.IsFocused() {
				window.Hide()
				return
			}
			showWindow()
		}
		showWindow()
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				showWindow()
			}
		})

		var trayErr error
		tray, trayErr = mygo.NewTray(mygo.TrayOptions{
			ID: "grove", Icon: trayIcon(), IconIsTemplate: true,
			Title: "0", ToolTip: "Grove dirty repositories",
		})
		if trayErr != nil {
			log.Printf("Grove menu bar item: %v", trayErr)
		} else {
			tray.OnClick(showWindow)
		}
		shortcutErr := mygo.GlobalShortcut.Register("Shift+CmdOrCtrl+G", toggleWindow)
		if shortcutErr != nil {
			log.Printf("Grove global shortcut: %v", shortcutErr)
		}
		if trayErr == nil || shortcutErr == nil {
			mygo.App.OnWindowAllClosed(func() {})
		}

		go func(ctx context.Context) {
			var shownCount int64
			for {
				select {
				case <-ctx.Done():
					return
				case <-redraw:
					current := controller.Snapshot()
					mygo.RunOnMain(func() {
						snapshot.Set(&current)
						if count := dirtyCount.Load(); tray != nil && count != shownCount {
							tray.SetTitle(strconv.FormatInt(count, 10))
							shownCount = count
						}
					})
				}
			}
		}(controller.ctx)
		actions.RefreshAll()
	})
	return mygo.App.Run()
}

func groveMenu(commands []views.WorkspaceCommand) *mygo.Menu {
	items := func(group string) []*mygo.MenuItem {
		var menu []*mygo.MenuItem
		for _, command := range commands {
			if command.Menu == group {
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
	appMenu := append([]*mygo.MenuItem{{Role: mygo.RoleAbout}, mygo.Separator()}, items("App")...)
	appMenu = append(appMenu, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleServices}, mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleHide}, &mygo.MenuItem{Role: mygo.RoleHideOthers}, &mygo.MenuItem{Role: mygo.RoleUnhide},
		mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit})
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: appMenu},
		{Role: mygo.RoleEditMenu},
		{Label: "Repository", Submenu: items("Repository")},
		{Label: "View", Submenu: items("View")},
		{Role: mygo.RoleWindowMenu},
		{Role: mygo.RoleHelp, Label: "Help", Submenu: items("Help")},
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
				hero := canopyDistance(px, py, 16, 4.5, 23.2, 5.4)
				companions := hero > 1.2 && (canopyDistance(px, py, 6.5, 10.5, 22.8, 4) <= 0 ||
					canopyDistance(px, py, 25.5, 9, 22.8, 4) <= 0)
				eye := math.Hypot(px-16, py-11.2) < 1.5
				companionStems := py >= 22.5 && (math.Abs(px-6.5) <= 0.9 || math.Abs(px-25.5) <= 0.9)
				heroStem := py >= 23 && math.Abs(px-16) <= 1.1
				rail := math.Hypot(px-min(28.2, max(3.8, px)), py-26.5) <= 1
				if (hero <= 0 && !eye) || companions || (py <= 26.5 && (companionStems || heroStem)) || rail {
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
