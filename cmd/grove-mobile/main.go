package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/mobile"
	"grove/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func main() {
	// Bind system credential storage (iOS Keychain / Android Keystore) once before Open.
	mobile.Secrets = mygo.Secrets
	mobile.SecretNotFound = mygo.ErrSecretNotFound

	mygo.App.SetName("Grove")

	uiState := views.NewUIState(true)
	// Strictly persist ONLY the non-sensitive whitelist (never AskPass, invites, sheets, or write targets).
	mygo.KeepState(uiState.Restorable())

	var win *mygo.Window
	bio := &biometricCoordinator{}
	var (
		updMu     sync.Mutex
		updMgr    *mobileUpdateManager
		updBridge *updateUIBridge
	)
	getUpdater := func() *mobileUpdateManager {
		updMu.Lock()
		defer updMu.Unlock()
		return updMgr
	}
	ensureUpdater := func(dataDir string) {
		updMu.Lock()
		if updMgr != nil {
			updMu.Unlock()
			return
		}
		cacheDir, err := mygo.App.Path(mygo.PathCache)
		if err != nil || cacheDir == "" {
			cacheDir = filepath.Join(dataDir, "cache")
		}
		// Seed initial network status on the main thread before starting workers
		// so background goroutines never block on synchronous mygo.Network.Status().
		ns := mygo.Network.Status()
		bridge := newUpdateUIBridge()
		cfg := defaultMobileUpdateConfig(
			dataDir,
			cacheDir,
			func(updater.Snapshot) { bridge.Notify() },
			bridge.Toast,
		)
		cfg.InitialOnline = ns.Online
		cfg.InitialMetered = ns.Metered
		mgr := newMobileUpdateManager(cfg)
		updMgr = mgr
		updBridge = bridge
		updMu.Unlock()

		go bridge.Run(
			mygo.RunOnMain,
			mgr.Snapshot,
			func(snap updater.Snapshot) { uiState.UpdateState.Set(snap) },
			func(msg string) { uiState.LocalToast.Set(msg) },
		)
		mgr.Start(context.Background())
	}

	life := newAppLifecycle(
		func() {
			bio.Cancel()
			mygo.RunOnMain(func() { uiState.OnSuspend() })
		},
		func() {
			mygo.RunOnMain(func() { uiState.OnResume() })
		},
	)

	stateSig := ui.NewSignalFunc(mobile.State{}, nil)
	initErrSig := ui.NewSignal("")
	actionsSig := ui.NewSignalFunc(mobile.Actions{}, nil)

	applySystemBars := func(dark bool) {
		if dark {
			mygo.SystemBars.SetStyle(mygo.BarStyleLight)
		} else {
			mygo.SystemBars.SetStyle(mygo.BarStyleDark)
		}
	}

	openController := func() {
		dataDir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			initErrSig.Set(fmt.Sprintf("Could not access the app data folder: %v", err))
			return
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			initErrSig.Set(fmt.Sprintf("Could not create the app data folder: %v", err))
			return
		}
		if saved := loadLastRepoKey(dataDir); saved.Path != "" {
			uiState.LastRepoKey.Set(saved)
		}
		uiState.OnSaveLastRepo = func(key app.RepoKey) error {
			return saveLastRepoKey(dataDir, key)
		}
		ensureUpdater(dataDir)

		redraw := make(chan struct{}, 1)
		done := make(chan struct{})
		notify := func() {
			select {
			case redraw <- struct{}{}:
			default:
			}
		}

		c, err := mobile.Open(dataDir, notify)
		if err != nil {
			close(done)
			initErrSig.Set(fmt.Sprintf("Could not initialize secure storage or remote sessions: %v", err))
			return
		}

		initErrSig.Set("")
		actionsSig.Set(c.Actions())
		snap := c.Snapshot()
		stateSig.Set(snap)

		life.Attach(c, func() { close(done) })

		go func() {
			for {
				select {
				case <-done:
					return
				case <-redraw:
					mygo.RunOnMain(func() {
						active := life.Controller()
						if active != nil {
							next := active.Snapshot()
							stateSig.Set(next)
							life.HandleSnapshot(next)
						}
					})
				}
			}
		}()
	}

	// Register deep links before App.Run so both cold-launch and Android singleTask
	// hot-launch grove-pair:// URLs are safely queued while paused and delivered once active.
	mygo.App.OnOpenURL(func(raw string) {
		life.HandleOpenURL(raw)
	})

	mygo.Power.OnSuspend(func() {
		life.HandleSuspend()
	})
	mygo.Power.OnResume(func() {
		life.HandleResume()
	})
	mygo.App.OnActivate(func(bool) {
		life.HandleResume()
	})
	mygo.Network.OnChanged(func(ns mygo.NetworkStatus) {
		life.HandleNetworkChanged(ns.Online)
		if u := getUpdater(); u != nil {
			u.HandleNetworkChanged(ns.Online, ns.Metered)
		}
	})
	mygo.App.OnQuit(func() {
		updMu.Lock()
		u, b := updMgr, updBridge
		updMgr, updBridge = nil, nil
		updMu.Unlock()
		if b != nil {
			b.Close()
		}
		if u != nil {
			u.Close()
		}
		life.HandleQuit()
	})

	mygo.App.WhenReady(func() {
		dark := mygo.Theme.IsDark()
		uiState.Dark.Set(dark)
		applySystemBars(dark)
		mygo.Theme.OnUpdated(func() {
			d := mygo.Theme.IsDark()
			uiState.Dark.Set(d)
			applySystemBars(d)
		})

		openController()

		hooks := views.PlatformHooks{
			StartQRScanner: func(onCode func(string)) (views.QRScanner, error) {
				if win == nil {
					return nil, errors.ErrUnsupported
				}
				return startMobileCameraScanner(win, onCode)
			},
			AuthenticateBiometric: func(reason string, done func(error)) {
				bio.Authenticate(reason, func(err error) {
					mygo.RunOnMain(func() { done(err) })
				})
			},
			CancelBiometric: bio.Cancel,
			HapticLight:     func() { mygo.Haptics.Light() },
			HapticSelection: func() { mygo.Haptics.Selection() },
			OnThemeToggle:   applySystemBars,
			UpdateEnabled:   runtime.GOOS == "android",
			CheckUpdate: func() {
				if u := getUpdater(); u != nil {
					u.CheckNow()
				}
			},
			DownloadUpdate: func(allowMetered bool) {
				if u := getUpdater(); u != nil {
					u.DownloadNow(allowMetered)
				}
			},
			InstallUpdate: func() {
				if u := getUpdater(); u != nil {
					u.InstallNow()
				}
			},
			OpenUpdateRelease: func() {
				if u := getUpdater(); u != nil {
					u.OpenReleasePage()
				}
			},
			OpenURL: func(rawURL string) {
				go func() { _ = mygo.Shell.OpenExternal(rawURL) }()
			},
			SetUpdatePolicy: func(policy string) {
				if u := getUpdater(); u != nil {
					u.SetPolicy(policy)
				}
			},
			RemindUpdateLater: func() {
				if u := getUpdater(); u != nil {
					u.RemindLater()
				}
			},
			SkipUpdateVersion: func() {
				if u := getUpdater(); u != nil {
					u.SkipVersion()
				}
			},
			ClearSkippedUpdate: func() {
				if u := getUpdater(); u != nil {
					u.ClearSkippedVersion()
				}
			},
		}

		win = mygo.NewWindow(mygo.WindowOptions{
			Title:  "Grove",
			Width:  390,
			Height: 844,
			Content: ui.View(func() {
				ui.Dynamic(func() {
					if errText := initErrSig.Get(); errText != "" {
						renderInitErrorScreen(uiState, errText, openController)
						return
					}
					views.Root(stateSig.Get, actionsSig.Get(), uiState, hooks)
				})
			}),
		})
		win.Show()
	})

	mygo.App.Run()
}

func renderInitErrorScreen(st *views.UIState, errText string, retry func()) {
	p := st.Palette()
	ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill),
		style.Padding(32, 24), style.Gap(16),
		style.Align(style.Center), style.Justify(style.Center),
		style.Background(p.BgPane),
	).Children(func() {
		ui.Text("Grove Mobile couldn't start").Style(
			style.FontSize(18), style.FontWeight(style.Bold), style.TextColor(p.TextPrimary),
		)
		ui.Text(errText).Style(
			style.FontSize(13), style.TextColor(p.Danger), style.TextAlign(style.Center),
		)
		ui.Text("Grove needs secure storage to protect your device's mTLS private key. It will never store the key in plain text.").Style(
			style.FontSize(12.5), style.TextColor(p.TextMuted), style.TextAlign(style.Center),
		)
		ui.ButtonBase().Label("Retry initialization").OnClick(retry).Style(
			style.MinHeight(44), style.Padding(0, 20), style.Radius(9),
			style.Align(style.Center), style.Justify(style.Center),
			style.Background(p.AccentFill),
		).Children(func() {
			fg := p.AccentText
			if !p.Dark {
				fg = p.TextInverse
			}
			ui.Text("Retry").Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(fg))
		})
	})
}
