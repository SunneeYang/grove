package main

import (
	"bytes"
	"context"
	"flag"
	"image"
	"image/color"
	"image/png"
	"log"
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
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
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
		})
	defer controller.Close()
	actions := controller.Actions()
	initial := controller.Snapshot()
	snapshot := ui.NewSignal(&initial)
	// Keep the sidebar and workspace dividers independent of snapshot redraws.
	splits := views.NewSplitState()
	var tray *mygo.Tray

	mygo.App.SetName("Grove")
	mygo.App.WhenReady(func() {
		updateTheme := func() { controller.setSystemAppearance(mygo.Theme.IsDark()) }
		updateTheme()
		current := controller.Snapshot()
		snapshot.Set(&current)
		mygo.Theme.OnUpdated(updateTheme)
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Role: mygo.RoleAppMenu},
			{Role: mygo.RoleEditMenu},
			{Role: mygo.RoleWindowMenu},
		}))

		var window *mygo.Window
		showWindow := func() {
			if window == nil {
				window = mygo.NewWindow(mygo.WindowOptions{
					Title: "Grove", Width: theme.DefaultWindowWidth, Height: theme.DefaultWindowHeight,
					MinWidth: theme.MinWindowWidth, MinHeight: theme.MinWindowHeight,
					Hidden: true, StateKey: "grove-main", TitleBarStyle: mygo.TitleBarHidden,
					BackgroundColor: "light-dark(#f2f2ef, #141517)",
					Content: ui.View(func() {
						ui.Shortcut(ui.Cmd, ui.KeyR, actions.RefreshAll)
						ui.Shortcut(ui.Cmd, ui.KeyB, func() { actions.OpenBranchModal("switch") })
						ui.Shortcut(ui.Cmd, ui.KeyEqual, actions.IncreaseFontSize)
						ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, actions.IncreaseFontSize)
						ui.Shortcut(ui.Cmd, ui.KeyMinus, actions.DecreaseFontSize)
						ui.Shortcut(ui.Cmd, ui.Key0, actions.ResetFontSizes)
						views.LiveRoot(snapshot, actions, splits)
					}),
				})
				window.OnFocus(controller.OnWindowFocus)
				window.OnClosed(func() { window = nil })
			}
			window.Show()
			window.Focus()
		}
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
		shortcutErr := mygo.GlobalShortcut.Register("CmdOrCtrl+Shift+G", toggleWindow)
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

func trayIcon() []byte {
	const glyph = "" +
		"     ##     " +
		"    ####    " +
		"   ######   " +
		"     ##     " +
		"    ####    " +
		"   ######   " +
		"  ########  " +
		"     ##     " +
		"    ####    " +
		"   ######   " +
		"  ########  " +
		"     ##     "
	icon := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for i, pixel := range glyph {
		if pixel == '#' {
			x, y := 4+2*(i%12), 4+2*(i/12)
			for dy := range 2 {
				for dx := range 2 {
					icon.SetNRGBA(x+dx, y+dy, color.NRGBA{A: 255})
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, icon); err != nil {
		return nil
	}
	return buf.Bytes()
}
