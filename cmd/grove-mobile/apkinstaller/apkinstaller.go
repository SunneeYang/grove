// Package apkinstaller launches Android's system package installer for a verified
// APK staged inside Grove Mobile's app-private cache or files directory.
package apkinstaller

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo"
)

const pluginID = "apkinstaller"

// ErrUnsupported reports that APK installation is unavailable on this platform.
var ErrUnsupported = errors.ErrUnsupported

// ErrPermissionRequired reports that Android's "Install unknown apps" permission
// is not yet granted for Grove; the plugin has opened the system settings screen.
var ErrPermissionRequired = errors.New("apkinstaller: install unknown apps permission required")

// Install hands a verified local APK file to Android's package installer via FileProvider.
func Install(ctx context.Context, apkPath string) error {
	path := strings.TrimSpace(apkPath)
	if path == "" {
		return errors.New("apkinstaller: apk path is required")
	}
	return mapError(mygo.Native(pluginID).Call(ctx, "install", map[string]string{"path": path}, nil))
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return ErrUnsupported
	}
	var n *mygo.NativeError
	if errors.As(err, &n) {
		switch n.Code {
		case "PermissionRequired":
			return ErrPermissionRequired
		case "NoPlugin":
			return ErrUnsupported
		}
	}
	return err
}
