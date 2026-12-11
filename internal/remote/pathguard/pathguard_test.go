package pathguard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAllowRepoAndSymlinkEscapes(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "work")
	sibling := filepath.Join(base, "work2")
	outside := filepath.Join(base, "outside")
	repo := filepath.Join(root, "app")
	outsideRepo := filepath.Join(outside, "secret")
	siblingRepo := filepath.Join(sibling, "app")
	linkedWT := filepath.Join(outside, "linked-wt")

	for _, dir := range []string{repo, outsideRepo, siblingRepo, linkedWT} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	escapeLink := filepath.Join(root, "escape-link")
	if err := os.Symlink(outsideRepo, escapeLink); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(root, "inside-link")
	if err := os.Symlink(repo, insideLink); err != nil {
		t.Fatal(err)
	}

	g, err := New([]string{root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Normal repo inside root succeeds.
	got, err := g.AllowRepo(repo)
	if err != nil {
		t.Fatalf("AllowRepo(repo): %v", err)
	}
	wantRepo, _ := filepath.EvalSymlinks(repo)
	if got != wantRepo {
		t.Fatalf("AllowRepo(repo) = %q, want %q", got, wantRepo)
	}

	// Symlink staying inside root succeeds and returns canonical target.
	got, err = g.AllowRepo(insideLink)
	if err != nil || got != wantRepo {
		t.Fatalf("AllowRepo(insideLink) = %q, %v; want %q", got, err, wantRepo)
	}

	// Symlink escaping outside root must be rejected.
	if _, err := g.AllowRepo(escapeLink); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowRepo(escapeLink) err = %v, want ErrPathOutsideRoots", err)
	}

	// ".." traversal escaping root must be rejected.
	if _, err := g.AllowRepo(filepath.Join(root, "..", "outside", "secret")); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowRepo(traversal) err = %v, want ErrPathOutsideRoots", err)
	}

	// Prefix trap (/work2 vs /work) must be rejected.
	if _, err := g.AllowRepo(siblingRepo); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowRepo(siblingRepo) err = %v, want ErrPathOutsideRoots", err)
	}

	// Relative path and NUL byte must be rejected.
	if _, err := g.AllowRepo("relative/repo"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowRepo(relative) err = %v, want ErrInvalidPath", err)
	}
	if _, err := g.AllowRepo(repo + "\x00bad"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowRepo(NUL) err = %v, want ErrInvalidPath", err)
	}

	// Linked worktree outside roots is rejected until registered as known.
	if _, err := g.AllowRepo(linkedWT); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowRepo(unregistered linkedWT) err = %v, want ErrPathOutsideRoots", err)
	}
	g.SetKnownWorktrees([]string{linkedWT})
	gotWT, err := g.AllowRepo(linkedWT)
	wantWT, _ := filepath.EvalSymlinks(linkedWT)
	if err != nil || gotWT != wantWT {
		t.Fatalf("AllowRepo(registered linkedWT) = %q, %v; want %q", gotWT, err, wantWT)
	}
	// Sibling of linked worktree must still be rejected.
	if _, err := g.AllowRepo(outsideRepo); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowRepo(outsideRepo) err = %v, want ErrPathOutsideRoots", err)
	}
}

func TestAllowWorktreeTargetNonExistentAndSymlinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	repo := filepath.Join(root, "repo")
	for _, dir := range []string{repo, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	escapeDir := filepath.Join(root, "link-out")
	if err := os.Symlink(outside, escapeDir); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(outside, "not-there"), dangling); err != nil {
		t.Fatal(err)
	}

	g, err := New([]string{root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Multi-level non-existent path inside roots is allowed.
	target := filepath.Join(root, "wt-group", "feature-a")
	got, err := g.AllowWorktreeTarget(repo, target)
	if err != nil {
		t.Fatalf("AllowWorktreeTarget(nested new): %v", err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	want := filepath.Join(resolvedRoot, "wt-group", "feature-a")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Relative target staying inside roots is allowed.
	gotRel, err := g.AllowWorktreeTarget(repo, "../repo-wt")
	if err != nil || gotRel != filepath.Join(resolvedRoot, "repo-wt") {
		t.Fatalf("AllowWorktreeTarget(relative inside) = %q, %v", gotRel, err)
	}

	// Relative target escaping roots via .. is rejected.
	if _, err := g.AllowWorktreeTarget(repo, "../../outside/wt"); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowWorktreeTarget(relative escape) err = %v, want ErrPathOutsideRoots", err)
	}

	// Target equal to root itself is rejected (must be strictly inside roots).
	if _, err := g.AllowWorktreeTarget(repo, root); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowWorktreeTarget(root itself) err = %v, want ErrPathOutsideRoots", err)
	}

	// Non-existent target under a symlink pointing outside roots is rejected.
	if _, err := g.AllowWorktreeTarget(repo, filepath.Join(escapeDir, "nested", "new-wt")); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowWorktreeTarget(symlink ancestor escape) err = %v, want ErrPathOutsideRoots", err)
	}

	// Dangling symlink pointing outside roots must be rejected.
	if _, err := g.AllowWorktreeTarget(repo, dangling); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowWorktreeTarget(dangling) err = %v, want ErrInvalidPath", err)
	}

	// Target under a non-allowed repo is rejected.
	if _, err := g.AllowWorktreeTarget(outside, target); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowWorktreeTarget(outside repo) err = %v, want ErrPathOutsideRoots", err)
	}
}

type fakeFileInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }

func TestWindowsHardeningCrossPlatform(t *testing.T) {
	// Simulated Windows filesystem so all Windows security rules run on macOS/Linux CI too.
	existing := map[string]string{
		`C:\Work`:          `C:\Work`,
		`C:\Work\Repo`:     `C:\Work\Repo`,
		`C:\Work\LinkOut`:  `D:\Secret`,
		`C:\Work\LinkUNC`:  `\\evil\share`,
		`C:\Work2\Repo`:    `C:\Work2\Repo`,
		`D:\Secret`:        `D:\Secret`,
		`C:\Work\Dangling`: "", // sentinel for dangling symlink below
		`C:\External\WT`:   `C:\External\WT`,
	}
	hooks := fsHooks{
		evalSymlinks: func(p string) (string, error) {
			for k, v := range existing {
				if equalFold(k, p) {
					if v == "" {
						return "", fs.ErrNotExist
					}
					return v, nil
				}
			}
			return "", fs.ErrNotExist
		},
		lstat: func(p string) (os.FileInfo, error) {
			if equalFold(p, `C:\Work\Dangling`) {
				return fakeFileInfo{name: "Dangling", mode: os.ModeSymlink}, nil
			}
			return nil, fs.ErrNotExist
		},
	}

	g, err := newWithHooks([]string{`c:\Work`}, "windows", hooks)
	if err != nil {
		t.Fatalf("newWithHooks: %v", err)
	}

	// Case-insensitive match and slash normalization work on Windows.
	got, err := g.AllowRepo(`c:/work/repo`)
	if err != nil || got != `C:\Work\Repo` {
		t.Fatalf("AllowRepo(case-insensitive) = %q, %v; want C:\\Work\\Repo", got, err)
	}

	// Linked worktree registered case-insensitively.
	g.SetKnownWorktrees([]string{`C:\External\WT`})
	if gotWT, err := g.AllowRepo(`c:\external\wt`); err != nil || gotWT != `C:\External\WT` {
		t.Fatalf("AllowRepo(known WT) = %q, %v", gotWT, err)
	}

	// Non-existent nested worktree target inside C:\Work (case-insensitive) succeeds.
	gotTarget, err := g.AllowWorktreeTarget(`c:\work\repo`, `c:\WORK\new-wt\sub`)
	if err != nil || gotTarget != `C:\Work\new-wt\sub` {
		t.Fatalf("AllowWorktreeTarget(new nested) = %q, %v", gotTarget, err)
	}

	// Relative target staying inside C:\Work succeeds.
	gotRel, err := g.AllowWorktreeTarget(`C:\Work\Repo`, `..\repo-feat`)
	if err != nil || gotRel != `C:\Work\repo-feat` {
		t.Fatalf("AllowWorktreeTarget(relative) = %q, %v", gotRel, err)
	}

	invalidCases := []struct {
		name string
		path string
	}{
		{"UNC backslash", `\\server\share\repo`},
		{"UNC forward slash", `//server/share/repo`},
		{"UNC mixed slash", `/\server\share`},
		{"device dot", `\\.\C:\Work\Repo`},
		{"device question", `\\?\C:\Work\Repo`},
		{"drive-relative", `C:Work\Repo`},
		{"drive-only", `C:`},
		{"root-relative", `\Work\Repo`},
		{"NTFS ADS on file", `C:\Work\Repo:hidden`},
		{"NTFS ADS nested", `C:\Work\Repo\file.txt:Zone.Identifier`},
		{"NUL byte", "C:\\Work\\Repo\x00"},
	}
	for _, tc := range invalidCases {
		t.Run("AllowRepo/"+tc.name, func(t *testing.T) {
			if _, err := g.AllowRepo(tc.path); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("AllowRepo(%q) err = %v, want ErrInvalidPath", tc.path, err)
			}
		})
		t.Run("AllowWorktreeTarget/"+tc.name, func(t *testing.T) {
			if _, err := g.AllowWorktreeTarget(`C:\Work\Repo`, tc.path); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("AllowWorktreeTarget(%q) err = %v, want ErrInvalidPath", tc.path, err)
			}
		})
	}

	// Relative ADS in AllowWorktreeTarget rejected.
	if _, err := g.AllowWorktreeTarget(`C:\Work\Repo`, `sub:stream`); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowWorktreeTarget(relative ADS) err = %v, want ErrInvalidPath", err)
	}

	// Sibling prefix trap (C:\Work2 vs C:\Work), drive mismatch (D:\Secret), symlink escapes.
	outsideCases := []string{
		`C:\Work2\Repo`,
		`D:\Secret`,
		`C:\Work\LinkOut`,
		`C:\Work\..\Work2\Repo`,
	}
	for _, p := range outsideCases {
		if _, err := g.AllowRepo(p); !errors.Is(err, ErrPathOutsideRoots) {
			t.Fatalf("AllowRepo(%q) err = %v, want ErrPathOutsideRoots", p, err)
		}
	}

	// Symlink resolving to UNC path is rejected as invalid.
	if _, err := g.AllowRepo(`C:\Work\LinkUNC`); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowRepo(LinkUNC) err = %v, want ErrInvalidPath", err)
	}

	// Non-existent worktree target under symlink pointing to D:\Secret is rejected.
	if _, err := g.AllowWorktreeTarget(`C:\Work\Repo`, `C:\Work\LinkOut\new-wt`); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("AllowWorktreeTarget(LinkOut/new-wt) err = %v, want ErrPathOutsideRoots", err)
	}

	// Dangling symlink on Windows rejected.
	if _, err := g.AllowWorktreeTarget(`C:\Work\Repo`, `C:\Work\Dangling`); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("AllowWorktreeTarget(Dangling) err = %v, want ErrInvalidPath", err)
	}

	// Invalid root rejected in NewForOS.
	if _, err := NewForOS([]string{`\\server\share`}, "windows"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("NewForOS(UNC root) err = %v, want ErrInvalidPath", err)
	}
}

func TestRestrictToSubset(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "work")
	rootB := filepath.Join(base, "extra")
	sibling := filepath.Join(base, "work2")
	outside := filepath.Join(base, "outside")
	subA1 := filepath.Join(rootA, "team-a")
	subA2 := filepath.Join(rootA, "team-b", "nested")
	subB := filepath.Join(rootB, "proj")

	for _, dir := range []string{subA1, subA2, subB, sibling, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	escapeLink := filepath.Join(rootA, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(rootA, "inside-link")
	if err := os.Symlink(subA1, insideLink); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(rootA, "dangling")
	if err := os.Symlink(filepath.Join(outside, "missing"), dangling); err != nil {
		t.Fatal(err)
	}

	// Nil or empty-root guard must reject with ErrPathOutsideRoots.
	var nilGuard *Guard
	if _, err := nilGuard.RestrictToSubset([]string{subA1}); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("nil.RestrictToSubset err = %v, want ErrPathOutsideRoots", err)
	}
	emptyGuard, err := New(nil)
	if err != nil {
		t.Fatalf("New(nil): %v", err)
	}
	if _, err := emptyGuard.RestrictToSubset([]string{subA1}); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("empty.RestrictToSubset err = %v, want ErrPathOutsideRoots", err)
	}

	g, err := New([]string{rootA, rootB})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Empty or whitespace-only requested slice returns ErrInvalidPath.
	for _, req := range [][]string{nil, {}, {"", "   ", "\t"}} {
		if _, err := g.RestrictToSubset(req); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("RestrictToSubset(%q) err = %v, want ErrInvalidPath", req, err)
		}
	}

	// Single equal-to-root subset succeeds.
	same, err := g.RestrictToSubset([]string{rootA})
	if err != nil {
		t.Fatalf("RestrictToSubset(rootA): %v", err)
	}
	wantRootA, _ := filepath.EvalSymlinks(rootA)
	if got := same.Roots(); len(got) != 1 || got[0] != wantRootA {
		t.Fatalf("same.Roots() = %v, want [%s]", got, wantRootA)
	}

	// Multiple subsets + inside symlink + deduplication + whitespace skip.
	sub, err := g.RestrictToSubset([]string{" ", subA1, insideLink, subA2, subB, subA1})
	if err != nil {
		t.Fatalf("RestrictToSubset(multi): %v", err)
	}
	wantSubA1, _ := filepath.EvalSymlinks(subA1)
	wantSubA2, _ := filepath.EvalSymlinks(subA2)
	wantSubB, _ := filepath.EvalSymlinks(subB)
	gotRoots := sub.Roots()
	wantRoots := []string{wantSubA1, wantSubA2, wantSubB}
	if len(gotRoots) != len(wantRoots) {
		t.Fatalf("sub.Roots() = %v, want %v", gotRoots, wantRoots)
	}
	for i := range wantRoots {
		if gotRoots[i] != wantRoots[i] {
			t.Fatalf("sub.Roots()[%d] = %q, want %q", i, gotRoots[i], wantRoots[i])
		}
	}
	// Narrowed guard allows paths inside subset and rejects excluded dirs under parent root.
	if _, err := sub.AllowRepo(subA1); err != nil {
		t.Fatalf("sub.AllowRepo(subA1): %v", err)
	}
	if _, err := sub.AllowRepo(rootA); !errors.Is(err, ErrPathOutsideRoots) {
		t.Fatalf("sub.AllowRepo(rootA) err = %v, want ErrPathOutsideRoots", err)
	}

	// Reject paths outside roots, sibling prefix, traversal, and escaping symlinks.
	outsideCases := []struct {
		name string
		req  []string
	}{
		{"outside", []string{outside}},
		{"sibling prefix", []string{sibling}},
		{"dotdot traversal", []string{filepath.Join(rootA, "..", "outside")}},
		{"mixed valid and outside", []string{subA1, outside}},
		{"symlink outside", []string{escapeLink}},
		{"nested under symlink outside", []string{filepath.Join(escapeLink, "sub")}},
	}
	for _, tc := range outsideCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := g.RestrictToSubset(tc.req); !errors.Is(err, ErrPathOutsideRoots) {
				t.Fatalf("RestrictToSubset(%v) err = %v, want ErrPathOutsideRoots", tc.req, err)
			}
		})
	}

	// Reject dangling symlink, relative path, and NUL byte as ErrInvalidPath.
	invalidCases := []struct {
		name string
		req  []string
	}{
		{"dangling symlink", []string{dangling}},
		{"nested under dangling symlink", []string{filepath.Join(dangling, "child")}},
		{"relative path", []string{"team-a"}},
		{"NUL byte", []string{subA1 + "\x00"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := g.RestrictToSubset(tc.req); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("RestrictToSubset(%v) err = %v, want ErrInvalidPath", tc.req, err)
			}
		})
	}
}

func TestRestrictToSubsetWindows(t *testing.T) {
	g, err := NewForOS([]string{`C:\Work`, `D:\Projects`}, "windows")
	if err != nil {
		t.Fatalf("NewForOS: %v", err)
	}

	// Case-insensitive match, slash normalization, and deduplication.
	sub, err := g.RestrictToSubset([]string{`c:/work/TeamA`, `C:\WORK\teama`, `d:\projects\app`})
	if err != nil {
		t.Fatalf("RestrictToSubset(windows valid): %v", err)
	}
	got := sub.Roots()
	if len(got) != 2 || got[0] != `C:\work\TeamA` || got[1] != `D:\projects\app` {
		t.Fatalf("windows subset roots = %v", got)
	}

	// Cross-drive, sibling prefix, and traversal must fail with ErrPathOutsideRoots.
	for _, p := range []string{`E:\Work\TeamA`, `C:\Work2\TeamA`, `C:\Work\..\Other`} {
		if _, err := g.RestrictToSubset([]string{p}); !errors.Is(err, ErrPathOutsideRoots) {
			t.Fatalf("RestrictToSubset(%q) err = %v, want ErrPathOutsideRoots", p, err)
		}
	}

	// UNC, ADS, drive-relative, and relative paths must fail with ErrInvalidPath.
	for _, p := range []string{`\\server\share`, `C:\Work\sub:ads`, `C:Work\sub`, `Work\sub`} {
		if _, err := g.RestrictToSubset([]string{p}); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("RestrictToSubset(%q) err = %v, want ErrInvalidPath", p, err)
		}
	}
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
