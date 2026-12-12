package internal_test

import (
	"errors"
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

var uiPackages = []string{
	"github.com/egoist/mygo",
	"github.com/charmbracelet/bubbletea",
	"github.com/charmbracelet/lipgloss",
}

func TestCoreDoesNotImportUI(t *testing.T) {
	checkForbiddenImports(t, "core", uiPackages)
}

func TestCoreDoesNotImportRemote(t *testing.T) {
	checkForbiddenImports(t, "core", []string{"grove/internal/remote"})
}

func TestRemoteDoesNotImportUI(t *testing.T) {
	if _, err := os.Stat("remote"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("internal/remote not yet present")
	}
	forbidden := append(append([]string(nil), uiPackages...), "grove/cmd")
	checkForbiddenImports(t, "remote", forbidden)
}

func TestFrontendsUseRemoteRuntime(t *testing.T) {
	forbiddenImports := []string{
		"grove/internal/remote/client",
		"grove/internal/remote/rpc",
		"grove/internal/remote/pathguard",
	}
	forbiddenCalls := map[string]map[string]bool{
		"grove/internal/remote/peer":   {"OpenStore": true, "OpenStoreWithKeys": true, "NewClient": true, "Dial": true},
		"grove/internal/remote/server": {"NewPeerHost": true, "NewHandler": true},
		"grove/internal/remote/ssh":    {"NewBootstrapper": true},
	}
	for _, root := range []string{"../cmd/grove-gui", "../cmd/grove", "../cmd/grove-mobile", "mobile"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(path) != ".go" {
				return err
			}
			base := filepath.Base(path)
			if strings.HasSuffix(base, "_test.go") || path == filepath.Join("../cmd/grove", "remote_serve.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			aliases := make(map[string]string)
			for _, spec := range file.Imports {
				imp, _ := strconv.Unquote(spec.Path.Value)
				for _, bad := range forbiddenImports {
					if imp == bad || strings.HasPrefix(imp, bad+"/") {
						t.Errorf("%s: frontend must use internal/remote/runtime instead of %q", fset.Position(spec.Pos()), imp)
					}
				}
				if (root == "mobile" || root == "../cmd/grove-mobile") && (imp == "os/exec" || strings.HasPrefix(imp, "grove/internal/remote/") && imp != "grove/internal/remote/runtime") {
					t.Errorf("%s: mobile must use the Peer runtime, found %q", fset.Position(spec.Pos()), imp)
				}
				if _, watched := forbiddenCalls[imp]; watched {
					alias := filepath.Base(imp)
					if spec.Name != nil {
						alias = spec.Name.Name
					}
					aliases[alias] = imp
				}
			}
			if len(aliases) == 0 {
				return nil
			}
			for node := range ast.Preorder(file) {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					continue
				}
				sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
				if !ok {
					continue
				}
				ident, ok := sel.X.(*ast.Ident)
				if !ok || ident.Obj != nil {
					continue
				}
				if imp, ok := aliases[ident.Name]; ok && forbiddenCalls[imp][sel.Sel.Name] {
					t.Errorf("%s: frontend must delegate %s.%s to internal/remote/runtime", fset.Position(call.Pos()), filepath.Base(imp), sel.Sel.Name)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAppDoesNotImportUI(t *testing.T) {
	forbidden := append(append([]string(nil), uiPackages...), "grove/cmd")
	checkForbiddenImports(t, "app", forbidden)
	checkForbiddenImports(t, "mobile", forbidden)
}

func checkForbiddenImports(t *testing.T, root string, forbidden []string) {
	t.Helper()
	checkGoFiles(t, root, parser.ImportsOnly, func(fset *token.FileSet, file *ast.File) {
		for _, spec := range file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			for _, pkg := range forbidden {
				if path == pkg || strings.HasPrefix(path, pkg+"/") {
					t.Errorf("%s: %s imports forbidden package %q", fset.Position(spec.Pos()), root, path)
				}
			}
		}
	})
}

func TestCommandsUseCoreForGit(t *testing.T) {
	for _, root := range []string{"../cmd/grove", "../cmd/grove-gui", "../cmd/grove-mobile", "mobile", "app"} {
		checkGoFiles(t, root, 0, func(fset *token.FileSet, file *ast.File) {
			for _, spec := range file.Imports {
				path, _ := strconv.Unquote(spec.Path.Value)
				if path != "os/exec" {
					continue
				}
				alias := "exec"
				if spec.Name != nil {
					alias = spec.Name.Name
				}
				for node := range ast.Preorder(file) {
					if call, ok := node.(*ast.CallExpr); ok && invokesGit(call, alias) {
						t.Errorf("%s: use internal/core services for Git commands", fset.Position(call.Pos()))
					}
				}
			}
		})
	}
}

// shortcut: checks direct executable literals, use type analysis if command names become indirect.
func invokesGit(call *ast.CallExpr, alias string) bool {
	var function *ast.Ident
	switch callee := ast.Unparen(call.Fun).(type) {
	case *ast.SelectorExpr:
		if pkg, ok := callee.X.(*ast.Ident); ok && pkg.Name == alias && pkg.Obj == nil {
			function = callee.Sel
		}
	case *ast.Ident:
		if alias == "." && callee.Obj == nil {
			function = callee
		}
	}
	if function == nil {
		return false
	}
	var arg int
	switch function.Name {
	case "Command":
	case "CommandContext":
		arg = 1
	default:
		return false
	}
	if len(call.Args) <= arg {
		return false
	}
	literal, ok := ast.Unparen(call.Args[arg]).(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return false
	}
	path, _ := strconv.Unquote(literal.Value)
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
	return name == "git" || name == "git-lfs"
}

func TestNoLibgit2Modules(t *testing.T) {
	data, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		entry, _, _ := strings.Cut(line, "//")
		entry = strings.ToLower(entry)
		if strings.Contains(entry, "libgit2") || strings.Contains(entry, "git2go") {
			t.Errorf("go.mod must use system Git, found %q", strings.TrimSpace(line))
		}
	}
}

func checkGoFiles(t *testing.T, root string, mode parser.Mode, check func(*token.FileSet, *ast.File)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".go" {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, mode)
		if err != nil {
			return err
		}
		check(fset, file)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
