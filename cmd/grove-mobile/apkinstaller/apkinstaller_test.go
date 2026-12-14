package apkinstaller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"
)

func TestPluginManifestAndKotlinSource(t *testing.T) {
	raw, err := os.ReadFile("mygo-plugin.json")
	if err != nil {
		t.Fatalf("read mygo-plugin.json: %v", err)
	}
	var manifest struct {
		Mobile struct {
			ID      string `json:"id"`
			Android struct {
				Sources     []string `json:"sources"`
				Class       string   `json:"class"`
				Permissions []string `json:"permissions"`
			} `json:"android"`
		} `json:"mobile"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse mygo-plugin.json: %v", err)
	}
	if manifest.Mobile.ID != pluginID {
		t.Fatalf("mobile.id = %q, want %q", manifest.Mobile.ID, pluginID)
	}
	if manifest.Mobile.Android.Class != "ApkInstallerPlugin" {
		t.Fatalf("android.class = %q, want ApkInstallerPlugin", manifest.Mobile.Android.Class)
	}
	if !slices.Contains(manifest.Mobile.Android.Permissions, "REQUEST_INSTALL_PACKAGES") {
		t.Fatalf("android.permissions = %v, want REQUEST_INSTALL_PACKAGES", manifest.Mobile.Android.Permissions)
	}
	var matches []string
	for _, pat := range manifest.Mobile.Android.Sources {
		m, err := filepath.Glob(filepath.FromSlash(pat))
		if err != nil {
			t.Fatalf("glob %q: %v", pat, err)
		}
		matches = append(matches, m...)
	}
	if len(matches) == 0 {
		t.Fatalf("no kotlin sources matched %v", manifest.Mobile.Android.Sources)
	}
}

func TestMapErrorAndEmptyPath(t *testing.T) {
	if err := Install(context.Background(), "   "); err == nil {
		t.Fatal("Install with empty path should fail")
	}
	if got := mapError(&mygo.NativeError{Code: "PermissionRequired"}); !errors.Is(got, ErrPermissionRequired) {
		t.Fatalf("mapError(PermissionRequired) = %v, want ErrPermissionRequired", got)
	}
	if got := mapError(&mygo.NativeError{Code: "NoPlugin"}); !errors.Is(got, ErrUnsupported) {
		t.Fatalf("mapError(NoPlugin) = %v, want ErrUnsupported", got)
	}
	if got := mapError(errors.ErrUnsupported); !errors.Is(got, ErrUnsupported) {
		t.Fatalf("mapError(ErrUnsupported) = %v, want ErrUnsupported", got)
	}
}
