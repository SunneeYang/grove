package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMobileBuildConfig(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatalf("read mygo.json: %v", err)
	}
	var cfg struct {
		Name       string   `json:"name"`
		Slug       string   `json:"slug"`
		Identifier string   `json:"identifier"`
		Icon       string   `json:"icon"`
		URLSchemes []string `json:"urlSchemes"`
		IOS        struct {
			MinimumSystemVersion string            `json:"minimumSystemVersion"`
			MultipleWindows      bool              `json:"multipleWindows"`
			LaunchScreen         map[string]string `json:"launchScreen"`
			InfoPlist            map[string]string `json:"infoPlist"`
		} `json:"ios"`
		Android struct {
			MinSDK       int               `json:"minSdk"`
			Permissions  []string          `json:"permissions"`
			AdaptiveIcon map[string]string `json:"adaptiveIcon"`
			Splash       string            `json:"splash"`
		} `json:"android"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mygo.json: %v", err)
	}
	if cfg.Name == "" || cfg.Identifier == "" {
		t.Fatalf("missing name/identifier: %+v", cfg)
	}
	if len(cfg.URLSchemes) == 0 || cfg.URLSchemes[0] != "grove-pair" {
		t.Fatalf("urlSchemes = %v, want grove-pair", cfg.URLSchemes)
	}
	for _, key := range []string{"NSCameraUsageDescription", "NSLocalNetworkUsageDescription", "NSFaceIDUsageDescription"} {
		if cfg.IOS.InfoPlist[key] == "" {
			t.Errorf("ios.infoPlist missing %s", key)
		}
	}
	if cfg.Android.MinSDK < 24 {
		t.Errorf("android.minSdk = %d, want >= 24", cfg.Android.MinSDK)
	}
	for _, path := range []string{cfg.Icon, cfg.IOS.LaunchScreen["image"], cfg.Android.AdaptiveIcon["foreground"]} {
		if path == "" {
			t.Errorf("missing icon/launch asset path in mygo.json")
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			t.Errorf("asset %q missing or empty: %v", path, err)
		}
	}
}

func TestMobileArchitectureBoundaries(t *testing.T) {
	forbiddenImports := []string{
		"grove/internal/remote/client",
		"grove/internal/remote/rpc",
		"grove/internal/remote/pathguard",
		"grove/internal/remote/peer",
		"grove/internal/remote/server",
		"grove/internal/remote/ssh",
		"grove/internal/core/gitexec",
		"os/exec",
	}
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			for _, bad := range forbiddenImports {
				if imp == bad || strings.HasPrefix(imp, bad+"/") {
					t.Errorf("%s: cmd/grove-mobile must not import %q", fset.Position(spec.Pos()), imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMainWiresSystemSecretsBeforeOpen(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	var secretsPos, notFoundPos, openPos token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "mobile" {
						if sel.Sel.Name == "Secrets" && !secretsPos.IsValid() {
							secretsPos = sel.Pos()
						}
						if sel.Sel.Name == "SecretNotFound" && !notFoundPos.IsValid() {
							notFoundPos = sel.Pos()
						}
					}
				}
			}
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "mobile" && sel.Sel.Name == "Open" && !openPos.IsValid() {
					openPos = sel.Pos()
				}
			}
		}
		return true
	})
	if !secretsPos.IsValid() || !notFoundPos.IsValid() || !openPos.IsValid() {
		t.Fatalf("missing required wiring: secrets=%v notFound=%v open=%v", secretsPos.IsValid(), notFoundPos.IsValid(), openPos.IsValid())
	}
	if secretsPos >= openPos || notFoundPos >= openPos {
		t.Fatalf("mobile.Secrets and mobile.SecretNotFound must be assigned before mobile.Open")
	}
}

func TestMainKeepStateUsesStrictWhitelist(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != "mygo" || sel.Sel.Name != "KeepState" {
			return true
		}
		found = true
		if len(call.Args) != 1 {
			t.Fatalf("mygo.KeepState expects 1 arg, got %d", len(call.Args))
		}
		argCall, ok := call.Args[0].(*ast.CallExpr)
		if !ok {
			t.Fatalf("mygo.KeepState must be called with uiState.Restorable(), not raw UIState")
		}
		argSel, ok := argCall.Fun.(*ast.SelectorExpr)
		if !ok || argSel.Sel.Name != "Restorable" {
			t.Fatalf("mygo.KeepState must receive .Restorable(), got %T", call.Args[0])
		}
		return true
	})
	if !found {
		t.Fatal("mygo.KeepState call not found in main.go")
	}
}
