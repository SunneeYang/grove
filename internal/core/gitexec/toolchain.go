package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	gitSourceAuto    = "auto"
	gitSourceBundled = "bundled"
	gitSourceSystem  = "system"
	gitSourceCustom  = "custom"

	toolchainProbeTimeout = 3 * time.Second
)

// RunnerOptions configures Git executable selection, SSH key injection, and
// interactive credential prompting for a Runner.
type RunnerOptions struct {
	GitSource     string         // auto | bundled | system | custom
	CustomGitPath string         // used when GitSource == "custom"
	SSHKeyPath    string         // optional private key path -> GIT_SSH_COMMAND
	AskPass       *AskPassServer // optional interactive prompt bridge
}

// ToolchainInfo summarizes the resolved Git and Git LFS binaries and versions.
type ToolchainInfo struct {
	Source           string // effective source: "bundled", "system", "custom"
	GitPath          string
	GitVersion       string
	LFSPath          string
	LFSVersion       string
	BundledAvailable bool
	BundledPath      string
	SystemPath       string
	Err              error
}

// Hook for tests to override bundled Git discovery without mutating global paths.
var findBundledGit = FindBundledGit

func normalizeRunnerOptions(opts RunnerOptions) RunnerOptions {
	opts.GitSource = strings.ToLower(strings.TrimSpace(opts.GitSource))
	if opts.GitSource == "" {
		opts.GitSource = gitSourceAuto
	}
	opts.CustomGitPath = strings.TrimSpace(opts.CustomGitPath)
	opts.SSHKeyPath = strings.TrimSpace(opts.SSHKeyPath)
	return opts
}

// FindBundledGit locates a Grove-bundled Git installation and optional sibling
// git-lfs binary, returning extra PATH directories to prepend for Git helpers.
func FindBundledGit() (gitPath, lfsPath string, extraPathDirs []string) {
	exe, _ := os.Executable()
	if exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
	}
	home, _ := os.UserHomeDir()
	localAppData := os.Getenv("LOCALAPPDATA")
	return findBundledGitIn(exe, home, localAppData, isExecutableFile)
}

func findBundledGitIn(exePath, home, localAppData string, isFile func(string) bool) (gitPath, lfsPath string, extraPathDirs []string) {
	return findBundledGitForOS(runtime.GOOS, exePath, home, localAppData, isFile)
}

func findBundledGitForOS(goos, exePath, home, localAppData string, isFile func(string) bool) (gitPath, lfsPath string, extraPathDirs []string) {
	if isFile == nil {
		return "", "", nil
	}
	var candidates []string
	if goos == "windows" {
		if exePath != "" {
			exeDir := dirOS(goos, exePath)
			candidates = append(candidates,
				joinOS(goos, exeDir, "git", "cmd", "git.exe"),
				joinOS(goos, exeDir, "git", "ucrt64", "bin", "git.exe"),
				joinOS(goos, exeDir, "git", "clangarm64", "bin", "git.exe"),
				joinOS(goos, exeDir, "git", "mingw64", "bin", "git.exe"),
				joinOS(goos, exeDir, "git", "bin", "git.exe"),
			)
		}
		if localAppData != "" {
			candidates = append(candidates,
				joinOS(goos, localAppData, "Grove", "git", "cmd", "git.exe"),
			)
		}
	} else {
		if exePath != "" {
			exeDir := dirOS(goos, exePath)
			candidates = append(candidates,
				joinOS(goos, exeDir, "git", "bin", "git"),
				joinOS(goos, exeDir, "..", "Resources", "git", "bin", "git"),
				joinOS(goos, exeDir, "..", "Resources", "git-instance", "bin", "git"),
			)
		}
		candidates = append(candidates, "/Applications/Grove.app/Contents/Resources/git/bin/git")
		if home != "" {
			candidates = append(candidates, joinOS(goos, home, ".config", "grove", "runtime", "git", "bin", "git"))
		}
	}

	for _, cand := range candidates {
		if !isFile(cand) {
			continue
		}
		gitPath = cand
		break
	}
	if gitPath == "" {
		return "", "", nil
	}

	gitBinDir := dirOS(goos, gitPath)
	gitRoot := dirOS(goos, gitBinDir)
	if goos == "windows" && strings.EqualFold(baseOS(goos, gitBinDir), "bin") {
		parentBase := strings.ToLower(baseOS(goos, gitRoot))
		if parentBase == "mingw64" || parentBase == "ucrt64" || parentBase == "clangarm64" {
			gitRoot = dirOS(goos, gitRoot)
		}
	}

	var lfsCandidates []string
	if goos == "windows" {
		lfsCandidates = []string{
			joinOS(goos, gitBinDir, "git-lfs.exe"),
			joinOS(goos, gitRoot, "cmd", "git-lfs.exe"),
			joinOS(goos, gitRoot, "ucrt64", "libexec", "git-core", "git-lfs.exe"),
			joinOS(goos, gitRoot, "ucrt64", "bin", "git-lfs.exe"),
			joinOS(goos, gitRoot, "clangarm64", "libexec", "git-core", "git-lfs.exe"),
			joinOS(goos, gitRoot, "clangarm64", "bin", "git-lfs.exe"),
			joinOS(goos, gitRoot, "mingw64", "libexec", "git-core", "git-lfs.exe"),
			joinOS(goos, gitRoot, "mingw64", "bin", "git-lfs.exe"),
			joinOS(goos, gitRoot, "bin", "git-lfs.exe"),
			joinOS(goos, gitRoot, "git-lfs", "git-lfs.exe"),
			joinOS(goos, gitRoot, "git-lfs.exe"),
		}
	} else {
		lfsCandidates = []string{
			joinOS(goos, gitBinDir, "git-lfs"),
			joinOS(goos, gitRoot, "git-lfs", "git-lfs"),
			joinOS(goos, gitRoot, "libexec", "git-core", "git-lfs"),
		}
	}
	for _, cand := range lfsCandidates {
		if isFile(cand) {
			lfsPath = cand
			break
		}
	}

	addDir := func(dir string) {
		if dir != "" && !slices.Contains(extraPathDirs, dir) {
			extraPathDirs = append(extraPathDirs, dir)
		}
	}
	addDir(gitBinDir)
	if goos == "windows" {
		addDir(joinOS(goos, gitRoot, "cmd"))
		addDir(joinOS(goos, gitRoot, "ucrt64", "bin"))
		addDir(joinOS(goos, gitRoot, "ucrt64", "libexec", "git-core"))
		addDir(joinOS(goos, gitRoot, "clangarm64", "bin"))
		addDir(joinOS(goos, gitRoot, "clangarm64", "libexec", "git-core"))
		addDir(joinOS(goos, gitRoot, "mingw64", "bin"))
		addDir(joinOS(goos, gitRoot, "mingw64", "libexec", "git-core"))
		addDir(joinOS(goos, gitRoot, "bin"))
		addDir(joinOS(goos, gitRoot, "libexec", "git-core"))
	} else {
		addDir(joinOS(goos, gitRoot, "bin"))
		addDir(joinOS(goos, gitRoot, "libexec", "git-core"))
	}
	if lfsPath != "" {
		addDir(dirOS(goos, lfsPath))
	}
	return gitPath, lfsPath, extraPathDirs
}

func isExecutableFile(p string) bool {
	if p == "" || strings.IndexByte(p, 0) >= 0 {
		return false
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func bundledGitEnvPaths(gitPath string) (execPath, templateDir string) {
	if runtime.GOOS == "windows" || gitPath == "" {
		return "", ""
	}
	gitRoot := filepath.Dir(filepath.Dir(gitPath))
	if info, err := os.Stat(filepath.Join(gitRoot, "libexec", "git-core")); err == nil && info.IsDir() {
		execPath = filepath.Join(gitRoot, "libexec", "git-core")
	}
	if info, err := os.Stat(filepath.Join(gitRoot, "share", "git-core", "templates")); err == nil && info.IsDir() {
		templateDir = filepath.Join(gitRoot, "share", "git-core", "templates")
	}
	return execPath, templateDir
}

// darwinSystemCredentialHelperDirs returns macOS system git-core directories
// that provide git-credential-osxkeychain. Appended after bundled paths so
// users with existing `credential.helper = osxkeychain` continue working when
// Grove runs its bundled dugite-native Git.
func darwinSystemCredentialHelperDirs() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	var dirs []string
	for _, dir := range []string{
		"/Library/Developer/CommandLineTools/usr/libexec/git-core",
		"/Applications/Xcode.app/Contents/Developer/usr/libexec/git-core",
	} {
		if isExecutableFile(filepath.Join(dir, "git-credential-osxkeychain")) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func appendPathDirs(basePath string, extra []string) string {
	if len(extra) == 0 {
		return basePath
	}
	var dirs []string
	for _, dir := range filepath.SplitList(basePath) {
		if dir != "" && filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range extra {
		if dir != "" && filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func resolveRunnerPaths(opts RunnerOptions, rawPATH string) *pathCache {
	opts = normalizeRunnerOptions(opts)
	sysSearchPath := augmentedPath(rawPATH)

	switch opts.GitSource {
	case gitSourceAuto:
		if bundledGit, bundledLFS, extraDirs := findBundledGit(); bundledGit != "" {
			searchPath := appendPathDirs(prependPathDirs(extraDirs, sysSearchPath), darwinSystemCredentialHelperDirs())
			lfsPath, lfsErr := bundledLFS, error(nil)
			if lfsPath == "" {
				lfsPath, lfsErr = lookPath("git-lfs", searchPath)
			}
			execPath, templateDir := bundledGitEnvPaths(bundledGit)
			return &pathCache{
				rawPATH:     rawPATH,
				searchPath:  searchPath,
				source:      gitSourceBundled,
				gitPath:     bundledGit,
				lfsPath:     lfsPath,
				lfsErr:      lfsErr,
				execPath:    execPath,
				templateDir: templateDir,
			}
		}
		gitPath, gitErr := lookPath("git", sysSearchPath)
		lfsPath, lfsErr := lookPath("git-lfs", sysSearchPath)
		return &pathCache{
			rawPATH:    rawPATH,
			searchPath: sysSearchPath,
			source:     gitSourceSystem,
			gitPath:    gitPath,
			gitErr:     gitErr,
			lfsPath:    lfsPath,
			lfsErr:     lfsErr,
		}

	case gitSourceBundled:
		bundledGit, bundledLFS, extraDirs := findBundledGit()
		if bundledGit == "" {
			err := errors.New("bundled Git is not installed")
			return &pathCache{
				rawPATH:    rawPATH,
				searchPath: sysSearchPath,
				source:     gitSourceBundled,
				gitErr:     err,
				lfsErr:     err,
			}
		}
		searchPath := appendPathDirs(prependPathDirs(extraDirs, sysSearchPath), darwinSystemCredentialHelperDirs())
		lfsPath, lfsErr := bundledLFS, error(nil)
		if lfsPath == "" {
			lfsPath, lfsErr = lookPath("git-lfs", searchPath)
		}
		execPath, templateDir := bundledGitEnvPaths(bundledGit)
		return &pathCache{
			rawPATH:     rawPATH,
			searchPath:  searchPath,
			source:      gitSourceBundled,
			gitPath:     bundledGit,
			lfsPath:     lfsPath,
			lfsErr:      lfsErr,
			execPath:    execPath,
			templateDir: templateDir,
		}

	case gitSourceSystem:
		gitPath, gitErr := lookPath("git", sysSearchPath)
		lfsPath, lfsErr := lookPath("git-lfs", sysSearchPath)
		return &pathCache{
			rawPATH:    rawPATH,
			searchPath: sysSearchPath,
			source:     gitSourceSystem,
			gitPath:    gitPath,
			gitErr:     gitErr,
			lfsPath:    lfsPath,
			lfsErr:     lfsErr,
		}

	case gitSourceCustom:
		customPath, err := validateCustomGitPath(opts.CustomGitPath)
		if err != nil {
			return &pathCache{
				rawPATH:    rawPATH,
				searchPath: sysSearchPath,
				source:     gitSourceCustom,
				gitErr:     err,
				lfsErr:     err,
			}
		}
		customDir := filepath.Dir(customPath)
		searchPath := prependPathDirs([]string{customDir}, sysSearchPath)
		lfsPath, lfsErr := findCustomLFS(customDir, searchPath)
		return &pathCache{
			rawPATH:    rawPATH,
			searchPath: searchPath,
			source:     gitSourceCustom,
			gitPath:    customPath,
			lfsPath:    lfsPath,
			lfsErr:     lfsErr,
		}

	default:
		err := fmt.Errorf("unsupported Git source %q", opts.GitSource)
		return &pathCache{
			rawPATH:    rawPATH,
			searchPath: sysSearchPath,
			source:     opts.GitSource,
			gitErr:     err,
			lfsErr:     err,
		}
	}
}

func validateCustomGitPath(customPath string) (string, error) {
	if customPath == "" {
		return "", errors.New("custom Git path is empty")
	}
	if strings.IndexByte(customPath, 0) >= 0 {
		return "", errors.New("custom Git path contains NUL byte")
	}
	info, err := os.Stat(customPath)
	if err != nil {
		return "", fmt.Errorf("custom Git executable %q: %w", customPath, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("custom Git path %q is a directory", customPath)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("custom Git path %q is not executable", customPath)
	}
	if abs, err := filepath.Abs(customPath); err == nil {
		return abs, nil
	}
	return customPath, nil
}

func findCustomLFS(customDir, searchPath string) (string, error) {
	lfsName := "git-lfs"
	if runtime.GOOS == "windows" {
		lfsName = "git-lfs.exe"
	}
	sibling := filepath.Join(customDir, lfsName)
	if isExecutableFile(sibling) {
		return sibling, nil
	}
	return lookPath("git-lfs", searchPath)
}

func prependPathDirs(extra []string, basePath string) string {
	var dirs []string
	for _, dir := range extra {
		if dir != "" && filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range filepath.SplitList(basePath) {
		if dir != "" && filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// ResolveToolchain resolves the active Git toolchain and probes versions with a
// short timeout, safely reporting missing or broken binaries in ToolchainInfo.Err.
func ResolveToolchain(ctx context.Context, opts RunnerOptions) ToolchainInfo {
	if ctx == nil {
		ctx = context.Background()
	}
	rawPATH := os.Getenv("PATH")
	sysSearchPath := augmentedPath(rawPATH)
	bundledGit, _, _ := findBundledGit()
	sysGit, _ := lookPath("git", sysSearchPath)
	paths := resolveRunnerPaths(opts, rawPATH)

	info := ToolchainInfo{
		Source:           paths.source,
		GitPath:          paths.gitPath,
		BundledAvailable: bundledGit != "",
		BundledPath:      bundledGit,
		SystemPath:       sysGit,
		Err:              paths.gitErr,
	}
	if paths.lfsErr == nil {
		info.LFSPath = paths.lfsPath
	}

	if paths.gitErr == nil && paths.gitPath != "" {
		ver, err := probeVersion(ctx, paths.gitPath, paths.searchPath, "--version")
		if err != nil {
			info.Err = err
		} else {
			info.GitVersion = ver
		}
	}
	if paths.lfsErr == nil && paths.lfsPath != "" {
		if ver, err := probeVersion(ctx, paths.lfsPath, paths.searchPath, "--version"); err == nil {
			info.LFSVersion = ver
		}
	}
	return info
}

func probeVersion(ctx context.Context, binary, searchPath string, args ...string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, toolchainProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binary, args...)
	configureCommand(cmd)
	buildGitEnv(cmd, "", searchPath)
	applyRunEnv(cmd, "", nil, true)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s %s: %w: %s", binary, strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("%s %s: %w", binary, strings.Join(args, " "), err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line), nil
}

// FormatGITSSHCommand builds a POSIX sh-safe GIT_SSH_COMMAND that injects
// keyPath without overriding ~/.ssh/config or breaking ssh-agent.
func FormatGITSSHCommand(keyPath string) string {
	return formatGITSSHCommandForOS(runtime.GOOS, keyPath)
}

func formatGITSSHCommandForOS(goos, keyPath string) string {
	keyPath = strings.TrimSpace(keyPath)
	if keyPath == "" || strings.IndexByte(keyPath, 0) >= 0 {
		return ""
	}
	if goos == "windows" {
		keyPath = strings.ReplaceAll(keyPath, "\\", "/")
	}
	quoted := "'" + strings.ReplaceAll(keyPath, "'", `'\''`) + "'"
	return "ssh -i " + quoted + " -o IdentitiesOnly=yes"
}

func joinOS(goos string, parts ...string) string {
	if goos != "windows" {
		return path.Join(parts...)
	}
	prefix := ""
	norm := make([]string, 0, len(parts))
	for i, part := range parts {
		if i == 0 && strings.HasPrefix(part, `\\`) {
			prefix = `\\`
			part = strings.TrimPrefix(part, `\\`)
		}
		norm = append(norm, strings.ReplaceAll(part, `\`, "/"))
	}
	joined := path.Join(norm...)
	return prefix + strings.ReplaceAll(joined, "/", `\`)
}

func dirOS(goos, p string) string {
	if goos != "windows" {
		return path.Dir(p)
	}
	prefix := ""
	if strings.HasPrefix(p, `\\`) {
		prefix = `\\`
		p = strings.TrimPrefix(p, `\\`)
	}
	d := path.Dir(strings.ReplaceAll(p, `\`, "/"))
	return prefix + strings.ReplaceAll(d, "/", `\`)
}

func baseOS(goos, p string) string {
	if goos != "windows" {
		return path.Base(p)
	}
	return path.Base(strings.ReplaceAll(p, `\`, "/"))
}
