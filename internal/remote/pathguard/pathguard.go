// Package pathguard enforces workspace root boundaries for remote RPC operations.
package pathguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

var (
	ErrInvalidPath      = errors.New("invalid path")
	ErrPathOutsideRoots = errors.New("path is outside configured roots")
)

type fsHooks struct {
	evalSymlinks func(string) (string, error)
	lstat        func(string) (os.FileInfo, error)
}

// Guard validates repository and worktree target paths against configured workspace roots.
type Guard struct {
	goos  string
	roots []string
	fs    fsHooks

	mu             sync.RWMutex
	knownWorktrees map[string]struct{}
}

// New creates a Guard for the current operating system using real filesystem resolution.
func New(roots []string) (*Guard, error) {
	return NewForOS(roots, runtime.GOOS)
}

// NewForOS creates a Guard enforcing path rules for target goos (defaults to runtime.GOOS).
func NewForOS(roots []string, goos string) (*Guard, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	hooks := defaultHooks(goos)
	return newWithHooks(roots, goos, hooks)
}

func defaultHooks(goos string) fsHooks {
	if goos == runtime.GOOS {
		return fsHooks{
			evalSymlinks: filepath.EvalSymlinks,
			lstat:        os.Lstat,
		}
	}
	return fsHooks{
		evalSymlinks: func(p string) (string, error) { return p, nil },
		lstat:        func(string) (os.FileInfo, error) { return nil, fs.ErrNotExist },
	}
}

func newWithHooks(roots []string, goos string, hooks fsHooks) (*Guard, error) {
	g := &Guard{
		goos:           goos,
		fs:             hooks,
		knownWorktrees: make(map[string]struct{}),
	}
	seen := make(map[string]struct{}, len(roots))
	for _, raw := range roots {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		cleaned, err := g.cleanAbsPath(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid root %q: %w", raw, err)
		}
		resolved := cleaned
		if eval, err := g.resolveExisting(cleaned); err == nil {
			resolved = eval
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("resolve root %q: %w", raw, err)
		}
		key := g.normKey(resolved)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		g.roots = append(g.roots, resolved)
	}
	return g, nil
}

// Roots returns a copy of the canonical configured root paths.
func (g *Guard) Roots() []string {
	if g == nil {
		return nil
	}
	return slices.Clone(g.roots)
}

// RestrictToSubset returns a narrower Guard whose roots are the validated subset of requested paths.
// Every requested path must resolve to a directory equal to or inside one of g's existing roots.
// Symlinks, "..", non-absolute paths, and paths outside g's roots are rejected with ErrInvalidPath or ErrPathOutsideRoots.
func (g *Guard) RestrictToSubset(requested []string) (*Guard, error) {
	if g == nil || len(g.roots) == 0 {
		return nil, ErrPathOutsideRoots
	}
	sub := &Guard{
		goos:           g.goos,
		fs:             g.fs,
		knownWorktrees: make(map[string]struct{}),
	}
	seen := make(map[string]struct{}, len(requested))
	for _, raw := range requested {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		cleaned, err := g.cleanAbsPath(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid root %q: %w", raw, err)
		}
		resolved, err := g.resolveWithAncestor(cleaned)
		if err != nil {
			return nil, err
		}
		if !g.withinAnyRoot(resolved, false) {
			return nil, fmt.Errorf("%w: %s", ErrPathOutsideRoots, raw)
		}
		key := g.normKey(resolved)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		sub.roots = append(sub.roots, resolved)
	}
	if len(sub.roots) == 0 {
		return nil, fmt.Errorf("%w: empty requested roots", ErrInvalidPath)
	}
	return sub, nil
}

// SetKnownWorktrees replaces the set of linked worktree paths discovered from repos inside roots.
func (g *Guard) SetKnownWorktrees(paths []string) {
	if g == nil {
		return
	}
	next := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		cleaned, err := g.cleanAbsPath(raw)
		if err != nil {
			continue
		}
		resolved, err := g.resolveExisting(cleaned)
		if err != nil {
			continue
		}
		next[g.normKey(resolved)] = struct{}{}
	}
	g.mu.Lock()
	g.knownWorktrees = next
	g.mu.Unlock()
}

// AllowRepo validates that an existing repository or known linked worktree path stays within roots.
func (g *Guard) AllowRepo(rawPath string) (string, error) {
	if g == nil || len(g.roots) == 0 {
		return "", ErrPathOutsideRoots
	}
	cleaned, err := g.cleanAbsPath(rawPath)
	if err != nil {
		return "", err
	}
	resolved, err := g.resolveExisting(cleaned)
	if err != nil {
		return "", err
	}
	if g.withinAnyRoot(resolved, false) || g.isKnownWorktree(resolved) {
		return resolved, nil
	}
	return "", fmt.Errorf("%w: %s", ErrPathOutsideRoots, rawPath)
}

// AllowWorktreeTarget validates repoPath and verifies that a (possibly not-yet-created)
// worktree targetPath resolves strictly inside configured roots.
func (g *Guard) AllowWorktreeTarget(repoPath, targetPath string) (string, error) {
	resolvedRepo, err := g.AllowRepo(repoPath)
	if err != nil {
		return "", err
	}
	cleanedTarget, err := g.cleanTargetPath(resolvedRepo, targetPath)
	if err != nil {
		return "", err
	}
	resolvedTarget, err := g.resolveWithAncestor(cleanedTarget)
	if err != nil {
		return "", err
	}
	if !g.withinAnyRoot(resolvedTarget, true) {
		return "", fmt.Errorf("%w: %s", ErrPathOutsideRoots, targetPath)
	}
	return resolvedTarget, nil
}

func (g *Guard) isWindows() bool {
	return g.goos == "windows"
}

func (g *Guard) normKey(cleanedAbs string) string {
	if g.isWindows() {
		return strings.ToLower(cleanedAbs)
	}
	return cleanedAbs
}

func (g *Guard) isKnownWorktree(resolved string) bool {
	key := g.normKey(resolved)
	g.mu.RLock()
	_, ok := g.knownWorktrees[key]
	g.mu.RUnlock()
	return ok
}

func (g *Guard) withinAnyRoot(candidate string, strict bool) bool {
	for _, root := range g.roots {
		if g.isWithinRoot(candidate, root, strict) {
			return true
		}
	}
	return false
}

func (g *Guard) resolveExisting(cleanedAbs string) (string, error) {
	resolved, err := g.fs.evalSymlinks(cleanedAbs)
	if err != nil {
		return "", err
	}
	return g.cleanAbsPath(resolved)
}

// resolveWithAncestor resolves cleanedAbs by walking up to the nearest existing ancestor,
// rejecting dangling symlinks along the path.
func (g *Guard) resolveWithAncestor(cleanedAbs string) (string, error) {
	cur := cleanedAbs
	var tail []string
	for {
		resolved, err := g.resolveExisting(cur)
		if err == nil {
			if len(tail) == 0 {
				return resolved, nil
			}
			slices.Reverse(tail)
			joined := g.joinOS(resolved, tail...)
			return g.cleanAbsPath(joined)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		// Reject a dangling symlink rather than walking past it to its parent.
		if info, lerr := g.fs.lstat(cur); lerr == nil && info != nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: dangling symlink %s", ErrInvalidPath, cur)
		}
		parent, base := g.splitParent(cur)
		if parent == cur || base == "" {
			return "", fmt.Errorf("%w: %s", ErrPathOutsideRoots, cleanedAbs)
		}
		tail = append(tail, base)
		cur = parent
	}
}

func (g *Guard) cleanAbsPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: empty or NUL byte", ErrInvalidPath)
	}
	if g.isWindows() {
		return cleanWindowsAbs(raw)
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: path must be absolute: %s", ErrInvalidPath, raw)
	}
	return path.Clean(raw), nil
}

func (g *Guard) cleanTargetPath(resolvedRepo, rawTarget string) (string, error) {
	if rawTarget == "" || strings.ContainsRune(rawTarget, '\x00') {
		return "", fmt.Errorf("%w: empty or NUL byte", ErrInvalidPath)
	}
	if g.isWindows() {
		if hasWindowsPrefixHazard(rawTarget) {
			return "", fmt.Errorf("%w: UNC or device path rejected: %s", ErrInvalidPath, rawTarget)
		}
		if isWindowsDriveAbs(rawTarget) {
			return cleanWindowsAbs(rawTarget)
		}
		// Reject drive-relative (C:foo), root-relative (\foo, /foo), and relative ADS (foo:bar).
		if strings.ContainsRune(rawTarget, ':') || rawTarget[0] == '\\' || rawTarget[0] == '/' {
			return "", fmt.Errorf("%w: invalid Windows target path: %s", ErrInvalidPath, rawTarget)
		}
		joined := g.joinOS(resolvedRepo, strings.ReplaceAll(rawTarget, "/", `\`))
		return cleanWindowsAbs(joined)
	}
	if strings.HasPrefix(rawTarget, "/") {
		return path.Clean(rawTarget), nil
	}
	return path.Clean(resolvedRepo + "/" + rawTarget), nil
}

func hasWindowsPrefixHazard(raw string) bool {
	if len(raw) >= 2 && (raw[0] == '\\' || raw[0] == '/') && (raw[1] == '\\' || raw[1] == '/') {
		return true
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsDriveAbs(raw string) bool {
	return len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/')
}

func cleanWindowsAbs(raw string) (string, error) {
	if hasWindowsPrefixHazard(raw) {
		return "", fmt.Errorf("%w: UNC or device path rejected: %s", ErrInvalidPath, raw)
	}
	if !isWindowsDriveAbs(raw) {
		return "", fmt.Errorf("%w: Windows path must be drive-absolute: %s", ErrInvalidPath, raw)
	}
	if strings.ContainsRune(raw[2:], ':') {
		return "", fmt.Errorf("%w: NTFS alternate data stream rejected: %s", ErrInvalidPath, raw)
	}
	drive := strings.ToUpper(raw[:2])
	rest := strings.ReplaceAll(raw[2:], `\`, "/")
	cleaned := path.Clean(rest)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return drive + strings.ReplaceAll(cleaned, "/", `\`), nil
}

func (g *Guard) isWithinRoot(candidate, root string, strict bool) bool {
	if g.isWindows() {
		if !isWindowsDriveAbs(candidate) || !isWindowsDriveAbs(root) {
			return false
		}
		if !strings.EqualFold(candidate[:2], root[:2]) {
			return false
		}
		candSlash := strings.ToLower(strings.ReplaceAll(candidate[2:], `\`, "/"))
		rootSlash := strings.ToLower(strings.ReplaceAll(root[2:], `\`, "/"))
		return isWithinSlashRoot(candSlash, rootSlash, strict)
	}
	return isWithinSlashRoot(candidate, root, strict)
}

func isWithinSlashRoot(candidate, root string, strict bool) bool {
	if root == "/" {
		if strict {
			return strings.HasPrefix(candidate, "/") && candidate != "/"
		}
		return strings.HasPrefix(candidate, "/")
	}
	if candidate == root {
		return !strict
	}
	return strings.HasPrefix(candidate, root+"/")
}

func (g *Guard) splitParent(cleanedAbs string) (parent, base string) {
	if g.isWindows() {
		drive := cleanedAbs[:2]
		rest := strings.ReplaceAll(cleanedAbs[2:], `\`, "/")
		if rest == "/" {
			return cleanedAbs, ""
		}
		p := path.Dir(rest)
		b := path.Base(rest)
		return drive + strings.ReplaceAll(p, "/", `\`), b
	}
	if cleanedAbs == "/" {
		return "/", ""
	}
	return path.Dir(cleanedAbs), path.Base(cleanedAbs)
}

func (g *Guard) joinOS(base string, elems ...string) string {
	if g.isWindows() {
		parts := make([]string, 0, 1+len(elems))
		parts = append(parts, strings.TrimRight(base, `\`))
		for _, e := range elems {
			parts = append(parts, strings.TrimLeft(strings.ReplaceAll(e, "/", `\`), `\`))
		}
		return strings.Join(parts, `\`)
	}
	parts := append([]string{base}, elems...)
	return path.Join(parts...)
}
