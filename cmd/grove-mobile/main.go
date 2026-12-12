package main

import (
	"errors"
	"fmt"
	"os"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/mobile"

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
			initErrSig.Set(fmt.Sprintf("无法获取应用私有数据目录：%v", err))
			return
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			initErrSig.Set(fmt.Sprintf("无法创建应用私有数据目录：%v", err))
			return
		}
		if saved := loadLastRepoKey(dataDir); saved.Path != "" {
			uiState.LastRepoKey.Set(saved)
		}
		uiState.OnSaveLastRepo = func(key app.RepoKey) error {
			return saveLastRepoKey(dataDir, key)
		}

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
			initErrSig.Set(fmt.Sprintf("初始化安全密钥存储或远端会话失败：%v", err))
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
	})
	mygo.App.OnQuit(func() {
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
		ui.Text("无法启动 Grove Mobile").Style(
			style.FontSize(18), style.FontWeight(style.Bold), style.TextColor(p.TextPrimary),
		)
		ui.Text(errText).Style(
			style.FontSize(13), style.TextColor(p.Danger), style.TextAlign(style.Center),
		)
		ui.Text("为保护设备 mTLS 私钥安全，系统密钥存储不可用时不会回退到明文存储。").Style(
			style.FontSize(12.5), style.TextColor(p.TextMuted), style.TextAlign(style.Center),
		)
		ui.ButtonBase().Label("重试初始化").OnClick(retry).Style(
			style.MinHeight(44), style.Padding(0, 20), style.Radius(9),
			style.Align(style.Center), style.Justify(style.Center),
			style.Background(p.AccentFill),
		).Children(func() {
			fg := p.AccentText
			if !p.Dark {
				fg = p.TextInverse
			}
			ui.Text("重试").Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(fg))
		})
	})
}
