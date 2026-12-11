package gitexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFindBundledGitUnixLayouts(t *testing.T) {
	t.Run("prefers exe sibling over app bundle and runtime", func(t *testing.T) {
		files := map[string]bool{
			"/opt/grove/git/bin/git":                                  true,
			"/opt/grove/git/bin/git-lfs":                              true,
			"/Applications/Grove.app/Contents/Resources/git/bin/git":  true,
			"/Users/alice/.config/grove/runtime/git/bin/git":          true,
		}
		gitPath, lfsPath, extra := findBundledGitForOS("darwin", "/opt/grove/grove", "/Users/alice", "", func(p string) bool {
			return files[p]
		})
		if gitPath != "/opt/grove/git/bin/git" {
			t.Fatalf("gitPath = %q", gitPath)
		}
		if lfsPath != "/opt/grove/git/bin/git-lfs" {
			t.Fatalf("lfsPath = %q", lfsPath)
		}
		wantExtra := []string{"/opt/grove/git/bin", "/opt/grove/git/libexec/git-core"}
		if !slices.Equal(extra, wantExtra) {
			t.Fatalf("extra = %v, want %v", extra, wantExtra)
		}
	})

	t.Run("macOS Resources git and git-lfs subdir", func(t *testing.T) {
		files := map[string]bool{
			"/Users/alice/Grove.app/Contents/Resources/git/bin/git":            true,
			"/Users/alice/Grove.app/Contents/Resources/git/git-lfs/git-lfs":    true,
		}
		gitPath, lfsPath, extra := findBundledGitForOS("darwin", "/Users/alice/Grove.app/Contents/MacOS/grove-gui", "/Users/alice", "", func(p string) bool {
			return files[p]
		})
		if gitPath != "/Users/alice/Grove.app/Contents/Resources/git/bin/git" {
			t.Fatalf("gitPath = %q", gitPath)
		}
		if lfsPath != "/Users/alice/Grove.app/Contents/Resources/git/git-lfs/git-lfs" {
			t.Fatalf("lfsPath = %q", lfsPath)
		}
		if !slices.Contains(extra, "/Users/alice/Grove.app/Contents/Resources/git/git-lfs") {
			t.Fatalf("extra %v missing git-lfs dir", extra)
		}
	})

	t.Run("git-instance fallback", func(t *testing.T) {
		files := map[string]bool{
			"/Users/alice/Grove.app/Contents/Resources/git-instance/bin/git": true,
		}
		gitPath, lfsPath, _ := findBundledGitForOS("darwin", "/Users/alice/Grove.app/Contents/MacOS/grove-gui", "/Users/alice", "", func(p string) bool {
			return files[p]
		})
		if gitPath != "/Users/alice/Grove.app/Contents/Resources/git-instance/bin/git" || lfsPath != "" {
			t.Fatalf("got git=%q lfs=%q", gitPath, lfsPath)
		}
	})

	t.Run("Applications bundle and home runtime fallback", func(t *testing.T) {
		appGit := "/Applications/Grove.app/Contents/Resources/git/bin/git"
		gitPath, _, _ := findBundledGitForOS("darwin", "/usr/local/bin/grove", "/Users/alice", "", func(p string) bool {
			return p == appGit
		})
		if gitPath != appGit {
			t.Fatalf("gitPath = %q, want %q", gitPath, appGit)
		}

		runtimeGit := "/Users/alice/.config/grove/runtime/git/bin/git"
		gitPath, _, _ = findBundledGitForOS("linux", "/usr/local/bin/grove", "/Users/alice", "", func(p string) bool {
			return p == runtimeGit
		})
		if gitPath != runtimeGit {
			t.Fatalf("gitPath = %q, want %q", gitPath, runtimeGit)
		}
	})

	t.Run("none found", func(t *testing.T) {
		gitPath, lfsPath, extra := findBundledGitForOS("darwin", "/usr/local/bin/grove", "/Users/alice", "", func(string) bool {
			return false
		})
		if gitPath != "" || lfsPath != "" || len(extra) != 0 {
			t.Fatalf("unexpected match: git=%q lfs=%q extra=%v", gitPath, lfsPath, extra)
		}
	})
}

func TestFindBundledGitWindowsLayouts(t *testing.T) {
	t.Run("exe sibling cmd git.exe and mingw64 lfs", func(t *testing.T) {
		files := map[string]bool{
			`C:\Program Files\Grove\git\cmd\git.exe`:             true,
			`C:\Program Files\Grove\git\mingw64\bin\git-lfs.exe`: true,
		}
		gitPath, lfsPath, extra := findBundledGitForOS("windows", `C:\Program Files\Grove\grove-gui.exe`, `C:\Users\Alice`, `C:\Users\Alice\AppData\Local`, func(p string) bool {
			return files[p]
		})
		if gitPath != `C:\Program Files\Grove\git\cmd\git.exe` {
			t.Fatalf("gitPath = %q", gitPath)
		}
		if lfsPath != `C:\Program Files\Grove\git\mingw64\bin\git-lfs.exe` {
			t.Fatalf("lfsPath = %q", lfsPath)
		}
		if !slices.Contains(extra, `C:\Program Files\Grove\git\cmd`) || !slices.Contains(extra, `C:\Program Files\Grove\git\mingw64\bin`) {
			t.Fatalf("extra = %v", extra)
		}
	})

	t.Run("dugite-native windows x64 ucrt64 and arm64 clangarm64 layouts", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			subdir string
		}{
			{"x64-ucrt64", "ucrt64"},
			{"arm64-clangarm64", "clangarm64"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				wantGit := `C:\Grove\git\cmd\git.exe`
				wantLFS := `C:\Grove\git\` + tc.subdir + `\libexec\git-core\git-lfs.exe`
				files := map[string]bool{wantGit: true, wantLFS: true}
				gitPath, lfsPath, extra := findBundledGitForOS("windows", `C:\Grove\grove-gui.exe`, "", "", func(p string) bool {
					return files[p]
				})
				if gitPath != wantGit || lfsPath != wantLFS {
					t.Fatalf("got git=%q lfs=%q, want git=%q lfs=%q", gitPath, lfsPath, wantGit, wantLFS)
				}
				if !slices.Contains(extra, `C:\Grove\git\`+tc.subdir+`\bin`) ||
					!slices.Contains(extra, `C:\Grove\git\`+tc.subdir+`\libexec\git-core`) {
					t.Fatalf("missing %s helper dirs in extra=%v", tc.subdir, extra)
				}
			})
		}
	})

	t.Run("mingw64 git.exe resolves git root cleanly", func(t *testing.T) {
		files := map[string]bool{
			`C:\Grove\git\mingw64\bin\git.exe`: true,
			`C:\Grove\git\git-lfs.exe`:         true,
		}
		gitPath, lfsPath, extra := findBundledGitForOS("windows", `C:\Grove\grove.exe`, "", "", func(p string) bool {
			return files[p]
		})
		if gitPath != `C:\Grove\git\mingw64\bin\git.exe` {
			t.Fatalf("gitPath = %q", gitPath)
		}
		if lfsPath != `C:\Grove\git\git-lfs.exe` {
			t.Fatalf("lfsPath = %q", lfsPath)
		}
		if !slices.Contains(extra, `C:\Grove\git`) {
			t.Fatalf("extra %v missing git-lfs parent dir", extra)
		}
	})

	t.Run("LOCALAPPDATA fallback", func(t *testing.T) {
		files := map[string]bool{
			`C:\Users\Alice\AppData\Local\Grove\git\cmd\git.exe`:     true,
			`C:\Users\Alice\AppData\Local\Grove\git\cmd\git-lfs.exe`: true,
		}
		gitPath, lfsPath, _ := findBundledGitForOS("windows", `C:\Tools\grove.exe`, "", `C:\Users\Alice\AppData\Local`, func(p string) bool {
			return files[p]
		})
		if gitPath != `C:\Users\Alice\AppData\Local\Grove\git\cmd\git.exe` || lfsPath != `C:\Users\Alice\AppData\Local\Grove\git\cmd\git-lfs.exe` {
			t.Fatalf("got git=%q lfs=%q", gitPath, lfsPath)
		}
	})
}

func TestFormatGITSSHCommand(t *testing.T) {
	cases := []struct {
		name string
		goos string
		key  string
		want string
	}{
		{"empty", "darwin", "", ""},
		{"whitespace", "darwin", "   \t ", ""},
		{"nul_rejected", "darwin", "/tmp/id\x00rsa", ""},
		{"unix_plain", "darwin", "/Users/alice/.ssh/id_ed25519", "ssh -i '/Users/alice/.ssh/id_ed25519' -o IdentitiesOnly=yes"},
		{"unix_spaces", "linux", "/home/alice/my keys/work key", "ssh -i '/home/alice/my keys/work key' -o IdentitiesOnly=yes"},
		{"unix_quotes_and_shell_meta", "darwin", `/Users/o'brien/$HOME/$(id)/key`, `ssh -i '/Users/o'\''brien/$HOME/$(id)/key' -o IdentitiesOnly=yes`},
		{"windows_slashes_and_spaces", "windows", `C:\Users\Alice Smith\.ssh\o'key`, `ssh -i 'C:/Users/Alice Smith/.ssh/o'\''key' -o IdentitiesOnly=yes`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatGITSSHCommandForOS(tc.goos, tc.key); got != tc.want {
				t.Fatalf("formatGITSSHCommandForOS(%q, %q) = %q, want %q", tc.goos, tc.key, got, tc.want)
			}
		})
	}
}

func TestRunnerGitSourceModesAndResolveToolchain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable shell scripts require POSIX sh")
	}

	makeFakeBin := func(t *testing.T, dir, name, version string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"--version\" ]; then\n" +
			"  printf '%s\\n' '" + version + "'\n" +
			"  exit 0\n" +
			"fi\n" +
			"printf 'marker:%s:%s\\n' '" + version + "' \"$1\"\n"
		if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}

	bundledRoot := t.TempDir()
	bundledBin := filepath.Join(bundledRoot, "bin")
	if err := os.MkdirAll(bundledBin, 0o700); err != nil {
		t.Fatal(err)
	}
	bundledGit := makeFakeBin(t, bundledBin, "git", "git version 2.99.0-bundled")
	bundledLFS := makeFakeBin(t, bundledBin, "git-lfs", "git-lfs/9.9.9-bundled")

	origFind := findBundledGit
	t.Cleanup(func() { findBundledGit = origFind })

	// 1. Bundled missing: bundled source returns clear error; auto falls back to system.
	findBundledGit = func() (string, string, []string) { return "", "", nil }
	bundledRunner := NewRunnerWithOptions(1, RunnerOptions{GitSource: "bundled"})
	if _, err := bundledRunner.Run(t.Context(), t.TempDir(), "--version"); err == nil || !strings.Contains(err.Error(), "bundled Git is not installed") {
		t.Fatalf("bundled missing error = %v", err)
	}
	if bundledRunner.HasLFS() {
		t.Fatal("HasLFS() should be false when bundled Git is missing")
	}
	infoMissing := ResolveToolchain(t.Context(), RunnerOptions{GitSource: "bundled"})
	if infoMissing.BundledAvailable || infoMissing.Err == nil || infoMissing.Source != "bundled" {
		t.Fatalf("ResolveToolchain(bundled missing) = %+v", infoMissing)
	}

	autoFallbackInfo := ResolveToolchain(t.Context(), RunnerOptions{GitSource: "auto"})
	if autoFallbackInfo.Err != nil || autoFallbackInfo.Source != "system" || !strings.HasPrefix(autoFallbackInfo.GitVersion, "git version ") {
		t.Fatalf("ResolveToolchain(auto fallback) = %+v", autoFallbackInfo)
	}

	// 2. Bundled available: auto & bundled prefer bundled; system ignores bundled.
	findBundledGit = func() (string, string, []string) {
		return bundledGit, bundledLFS, []string{bundledBin}
	}
	autoRunner := NewRunner(1)
	out, err := autoRunner.Run(t.Context(), t.TempDir(), "--version")
	if err != nil || strings.TrimSpace(out) != "git version 2.99.0-bundled" {
		t.Fatalf("auto with bundled = %q, %v", out, err)
	}
	if !autoRunner.HasLFS() {
		t.Fatal("auto runner with bundled git-lfs should report HasLFS=true")
	}
	lfsOut, err := autoRunner.RunLFS(t.Context(), t.TempDir(), "--version")
	if err != nil || strings.TrimSpace(lfsOut) != "git-lfs/9.9.9-bundled" {
		t.Fatalf("auto RunLFS = %q, %v", lfsOut, err)
	}

	sysRunner := NewRunnerWithOptions(1, RunnerOptions{GitSource: "system"})
	sysOut, err := sysRunner.Run(t.Context(), t.TempDir(), "--version")
	if err != nil || strings.Contains(sysOut, "bundled") || !strings.HasPrefix(sysOut, "git version ") {
		t.Fatalf("system runner ignored bundled? got %q, %v", sysOut, err)
	}

	infoAuto := ResolveToolchain(t.Context(), RunnerOptions{GitSource: "auto"})
	if infoAuto.Err != nil || infoAuto.Source != "bundled" || !infoAuto.BundledAvailable ||
		infoAuto.BundledPath != bundledGit || infoAuto.GitVersion != "git version 2.99.0-bundled" ||
		infoAuto.LFSPath != bundledLFS || infoAuto.LFSVersion != "git-lfs/9.9.9-bundled" {
		t.Fatalf("ResolveToolchain(auto bundled) = %+v", infoAuto)
	}

	// 3. Custom path: validation errors and valid binary + sibling git-lfs + cat-file.
	for _, tc := range []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"missing", filepath.Join(t.TempDir(), "no-such-git")},
		{"directory", t.TempDir()},
	} {
		r := NewRunnerWithOptions(1, RunnerOptions{GitSource: "custom", CustomGitPath: tc.path})
		if _, err := r.Run(t.Context(), t.TempDir(), "--version"); err == nil {
			t.Errorf("custom %s unexpectedly succeeded", tc.name)
		}
		info := ResolveToolchain(t.Context(), RunnerOptions{GitSource: "custom", CustomGitPath: tc.path})
		if info.Err == nil || info.Source != "custom" {
			t.Errorf("ResolveToolchain(custom %s) = %+v", tc.name, info)
		}
	}

	nonExec := filepath.Join(t.TempDir(), "not-exec")
	if err := os.WriteFile(nonExec, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRunnerWithOptions(1, RunnerOptions{GitSource: "custom", CustomGitPath: nonExec}).Run(t.Context(), t.TempDir(), "--version"); err == nil {
		t.Fatal("custom non-executable file should fail")
	}

	customDir := t.TempDir()
	customGit := makeFakeBin(t, customDir, "git", "git version 2.88.0-custom")
	customLFS := makeFakeBin(t, customDir, "git-lfs", "git-lfs/8.8.8-custom")
	customRunner := NewRunnerWithOptions(1, RunnerOptions{GitSource: "custom", CustomGitPath: customGit})
	if out, err := customRunner.Run(t.Context(), t.TempDir(), "--version"); err != nil || strings.TrimSpace(out) != "git version 2.88.0-custom" {
		t.Fatalf("custom Run = %q, %v", out, err)
	}
	if !customRunner.HasLFS() {
		t.Fatal("custom runner should find sibling git-lfs")
	}
	infoCustom := ResolveToolchain(t.Context(), RunnerOptions{GitSource: "custom", CustomGitPath: customGit})
	if infoCustom.Err != nil || infoCustom.Source != "custom" || infoCustom.GitPath != customGit ||
		infoCustom.GitVersion != "git version 2.88.0-custom" || infoCustom.LFSPath != customLFS ||
		infoCustom.LFSVersion != "git-lfs/8.8.8-custom" {
		t.Fatalf("ResolveToolchain(custom) = %+v", infoCustom)
	}

	// Verify cat-file worker also honors custom Git path.
	realSysGit := infoAuto.SystemPath
	if realSysGit != "" {
		findBundledGit = func() (string, string, []string) { return "", "", nil }
		repo, git := newTestRepo(t)
		writeTestFile(t, repo, "f.txt", "abc\n")
		git("add", "--", "f.txt")
		git("commit", "-m", "init")

		wrapperDir := t.TempDir()
		markerFile := filepath.Join(wrapperDir, "catfile-used")
		wrapperGit := filepath.Join(wrapperDir, "my-git")
		wrapperScript := "#!/bin/sh\n: > '" + markerFile + "'\nexec '" + realSysGit + "' \"$@\"\n"
		if err := os.WriteFile(wrapperGit, []byte(wrapperScript), 0o700); err != nil {
			t.Fatal(err)
		}
		wrappedRunner := NewRunnerWithOptions(2, RunnerOptions{GitSource: "custom", CustomGitPath: wrapperGit})
		defer wrappedRunner.Close()
		metas, err := wrappedRunner.CatFileBatchCheck(t.Context(), repo, []string{"HEAD:f.txt"})
		if err != nil || len(metas) != 1 || metas[0].Missing || metas[0].Size != 4 {
			t.Fatalf("CatFileBatchCheck via custom git = %+v, %v", metas, err)
		}
		if _, err := os.Stat(markerFile); err != nil {
			t.Fatalf("cat-file worker did not execute custom Git binary: %v", err)
		}
	}
}

func TestRunnerSSHKeyInjectionOverridesInherited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell alias probe requires POSIX sh")
	}
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /inherited/old_key")
	keyPath := "/tmp/my keys/o'brien_id_ed25519"
	runner := NewRunnerWithOptions(1, RunnerOptions{
		GitSource:  "system",
		SSHKeyPath: keyPath,
	})
	got, err := runner.Run(t.Context(), t.TempDir(), "-c", `alias.grove-ssh=!printf '%s' "$GIT_SSH_COMMAND"`, "grove-ssh")
	if err != nil {
		t.Fatal(err)
	}
	want := FormatGITSSHCommand(keyPath)
	if got != want {
		t.Fatalf("GIT_SSH_COMMAND = %q, want %q", got, want)
	}
}

func TestBundledGitEnvPathsAndNoAskPassGCM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bundled GIT_EXEC_PATH override is Unix-only")
	}

	root := t.TempDir()
	gitPath := filepath.Join(root, "bin", "git")
	execDir := filepath.Join(root, "libexec", "git-core")
	tmplDir := filepath.Join(root, "share", "git-core", "templates")
	for _, dir := range []string{filepath.Dir(gitPath), execDir, tmplDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(execDir, "git-credential-manager"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	gotExec, gotTmpl := bundledGitEnvPaths(gitPath)
	if gotExec != execDir || gotTmpl != tmplDir {
		t.Fatalf("bundledGitEnvPaths = (%q, %q), want (%q, %q)", gotExec, gotTmpl, execDir, tmplDir)
	}

	cmd := exec.Command(gitPath, "--version")
	cmd.Env = []string{"PATH=/usr/bin", "GIT_EXEC_PATH=/old", "GIT_TEMPLATE_DIR=/old-tmpl"}
	applyBundledGitEnv(cmd, &pathCache{execPath: gotExec, templateDir: gotTmpl})
	applyRunEnv(cmd, "", nil, true)

	env := make(map[string]string, len(cmd.Env))
	for _, e := range cmd.Env {
		if k, v, ok := strings.Cut(e, "="); ok {
			env[k] = v
		}
	}
	if env["GIT_EXEC_PATH"] != execDir {
		t.Fatalf("GIT_EXEC_PATH = %q, want %q", env["GIT_EXEC_PATH"], execDir)
	}
	if env["GIT_TEMPLATE_DIR"] != tmplDir {
		t.Fatalf("GIT_TEMPLATE_DIR = %q, want %q", env["GIT_TEMPLATE_DIR"], tmplDir)
	}
	if env["GCM_INTERACTIVE"] != "never" {
		t.Fatalf("GCM_INTERACTIVE = %q, want never", env["GCM_INTERACTIVE"])
	}

	origFind := findBundledGit
	t.Cleanup(func() { findBundledGit = origFind })
	findBundledGit = func() (string, string, []string) {
		return gitPath, "", []string{filepath.Dir(gitPath), execDir}
	}
	r := NewRunnerWithOptions(1, RunnerOptions{GitSource: "bundled"})
	if !r.HasHelper("git-credential-manager") {
		t.Fatal("HasHelper(git-credential-manager) = false, want true")
	}
	if r.HasHelper("git-credential-nonexistent-xyz") {
		t.Fatal("HasHelper(nonexistent) = true, want false")
	}
}
