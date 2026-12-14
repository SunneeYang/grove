package main

import (
	"context"
	"errors"
	"sync"

	"grove/cmd/grove-mobile/views"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/biometrics"
	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type cameraScanner struct {
	cam *camera.Camera
}

func (c *cameraScanner) Render() ui.Element {
	return ui.WebView(c.cam).Style(style.Width(style.Fill), style.Height(style.Fill))
}

func (c *cameraScanner) Destroy() {
	if c.cam != nil {
		c.cam.Destroy()
		c.cam = nil
	}
}

func startMobileCameraScanner(win *mygo.Window, onCode func(string)) (views.QRScanner, error) {
	cam, err := camera.New(win, camera.Options{
		OnCode: func(code camera.Code) {
			if onCode != nil {
				mygo.RunOnMain(func() { onCode(code.Text) })
			}
		},
	})
	if err != nil {
		return nil, err
	}
	return &cameraScanner{cam: cam}, nil
}

type biometricCoordinator struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (b *biometricCoordinator) Cancel() {
	b.mu.Lock()
	cancel := b.cancel
	b.cancel = nil
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (b *biometricCoordinator) Authenticate(reason string, done func(error)) {
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	prev := b.cancel
	b.cancel = cancel
	b.mu.Unlock()
	if prev != nil {
		prev()
	}

	go func() {
		defer cancel()
		kind, err := biometrics.Available(ctx)
		if err != nil {
			done(err)
			return
		}
		if kind == biometrics.None {
			done(errors.New("Set up biometrics or a device passcode first."))
			return
		}
		done(biometrics.Authenticate(ctx, reason))
	}()
}
