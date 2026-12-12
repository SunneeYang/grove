package mobile

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/remote/runtime"
)

type spyDiffService struct {
	app.DiffService
	reviewer diff.Reviewer
	mu       sync.Mutex
	lastOpts diff.DiffOptions
}

func (s *spyDiffService) GetFileDiff(ctx context.Context, repoPath, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	s.mu.Lock()
	s.lastOpts = opts
	s.mu.Unlock()
	return s.DiffService.GetFileDiff(ctx, repoPath, filePath, opts)
}

func (s *spyDiffService) ReviewChanges(ctx context.Context, repoPath string, opts diff.ReviewOptions) (diff.Review, error) {
	return s.reviewer.ReviewChanges(ctx, repoPath, opts)
}

func (s *spyDiffService) opts() diff.DiffOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOpts
}

type spyHistoryService struct {
	app.HistoryService
	mu       sync.Mutex
	lastOpts diff.DiffOptions
}

func (s *spyHistoryService) GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	s.mu.Lock()
	s.lastOpts = opts
	s.mu.Unlock()
	return s.HistoryService.GetCommitFileDiff(ctx, repoPath, commitHash, filePath, opts)
}

func (s *spyHistoryService) opts() diff.DiffOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOpts
}

type compactFixture struct {
	*Controller
	repo    string
	git     func(...string) string
	put     func(string, []byte)
	diffSpy *spyDiffService
	histSpy *spyHistoryService
}

func newCompactFixture(t *testing.T) compactFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(2)
	t.Cleanup(runner.Close)

	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Grove Test")
	git("config", "user.email", "test@example.invalid")
	put("init.txt", []byte("base\n"))
	git("add", "init.txt")
	git("commit", "-m", "initial")

	cfg := config.Default()
	cfg.Roots = []string{root}
	bus := eventbus.New()
	local := app.NewServices(cfg, bus)
	t.Cleanup(local.Close)

	diffSpy := &spyDiffService{DiffService: local.Diff, reviewer: local.Diff.(diff.Reviewer)}
	histSpy := &spyHistoryService{HistoryService: local.History}
	local.Diff = diffSpy
	local.History = histSpy

	ctx, cancel := context.WithCancel(context.Background())
	mgr := runtime.NewManager(runtime.Options{
		Config:        cfg,
		LocalServices: local,
		LocalBus:      bus,
		AuthStoreDir:  t.TempDir(),
	})
	mgr.Start(ctx)

	c := &Controller{
		ctx:     ctx,
		cancel:  cancel,
		mgr:     mgr,
		cfg:     *cfg,
		updates: make(chan struct{}, 1),
	}
	c.foreground, c.stopForeground = context.WithCancel(ctx)
	c.state.Hosts = mgr.Snapshots()
	t.Cleanup(c.Close)

	key := app.RepoKey{HostID: app.LocalHostID, Path: repo}
	c.mu.Lock()
	c.selectLocked(key)
	c.mu.Unlock()
	idle(t, c, false)

	return compactFixture{
		Controller: c,
		repo:       repo,
		git:        git,
		put:        put,
		diffSpy:    diffSpy,
		histSpy:    histSpy,
	}
}

func (f compactFixture) reload(t *testing.T) State {
	t.Helper()
	f.mu.Lock()
	f.Controller.reload()
	f.mu.Unlock()
	return idle(t, f.Controller, false)
}

func makePatternPNG(t *testing.T, w, h int, shift uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	state := uint32(0x9e3779b9) ^ uint32(shift)*0x85ebca6b
	for y := range h {
		for x := range w {
			state = state*1664525 + 1013904223
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x*3 + y*5 + int(state>>24)) & 0xff),
				G: uint8((x*7 + y*2 + int(state>>16)) & 0xff),
				B: uint8((x*11 + y*13 + int(state>>8)) & 0xff),
				A: 0xff,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompactTableDiffChangedOnlyAndAllRows(t *testing.T) {
	f := newCompactFixture(t)
	buildCSV := func(edits map[int]string) []byte {
		var b strings.Builder
		b.WriteString("id,name,value\n")
		for i := 1; i <= 50; i++ {
			v := fmt.Sprintf("v%d", i)
			if override, ok := edits[i]; ok {
				v = override
			}
			fmt.Fprintf(&b, "%d,item-%d,%s\n", i, i, v)
		}
		return []byte(b.String())
	}

	f.put("items.csv", buildCSV(nil))
	f.git("add", "items.csv")
	f.git("commit", "-m", "add 50-row table")

	f.put("items.csv", buildCSV(map[int]string{5: "changed-5", 42: "changed-42"}))
	s := f.reload(t)
	a := f.Actions()

	// Default compact mode omits the 48 unchanged rows.
	a.ShowFile(s.Target, File{Path: "items.csv"}, Options{})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Table == nil || len(s.Diff.Table.Sheets) != 1 {
		t.Fatalf("expected 1 table sheet, got diff=%+v", s.Diff)
	}
	sheet := s.Diff.Table.Sheets[0]
	if sheet.Modified != 2 {
		t.Fatalf("compact Modified = %d, want 2", sheet.Modified)
	}
	if len(sheet.Rows) != 2 {
		t.Fatalf("compact len(Rows) = %d, want 2 (omitting 48 unchanged rows)", len(sheet.Rows))
	}
	if got := f.diffSpy.opts(); !got.TableDiffOptions.ChangedOnly {
		t.Fatalf("expected ChangedOnly=true in default mode, got %+v", got.TableDiffOptions)
	}

	// AllTableRows=true returns all 50 rows.
	a.ShowFile(s.Target, File{Path: "items.csv"}, Options{AllTableRows: true})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Table == nil || len(s.Diff.Table.Sheets) != 1 {
		t.Fatalf("expected 1 table sheet in full mode, got diff=%+v", s.Diff)
	}
	sheet = s.Diff.Table.Sheets[0]
	if sheet.Modified != 2 {
		t.Fatalf("full Modified = %d, want 2", sheet.Modified)
	}
	if len(sheet.Rows) != 50 {
		t.Fatalf("full len(Rows) = %d, want 50", len(sheet.Rows))
	}
	if got := f.diffSpy.opts(); got.TableDiffOptions.ChangedOnly {
		t.Fatalf("expected ChangedOnly=false with AllTableRows=true, got %+v", got.TableDiffOptions)
	}
}

func TestCompactImageDiffMaxImageDimAndForce(t *testing.T) {
	f := newCompactFixture(t)
	oldPNG := makePatternPNG(t, 2000, 1200, 10)
	newPNG := makePatternPNG(t, 2000, 1200, 90)

	f.put("hero.png", oldPNG)
	f.git("add", "hero.png")
	f.git("commit", "-m", "add hero image")
	f.put("hero.png", newPNG)

	s := f.reload(t)
	a := f.Actions()

	// Default mode downscales preview payload to <= 1280 while preserving original dimensions & byte size.
	a.ShowFile(s.Target, File{Path: "hero.png"}, Options{})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Image == nil || s.Diff.Image.New == nil {
		t.Fatalf("expected image diff, got %+v", s.Diff)
	}
	gotNew := s.Diff.Image.New
	if gotNew.Width != 2000 || gotNew.Height != 1200 || gotNew.ByteSize != int64(len(newPNG)) {
		t.Fatalf("metadata mismatch: got %dx%d (%d bytes), want 2000x1200 (%d bytes)", gotNew.Width, gotNew.Height, gotNew.ByteSize, len(newPNG))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(gotNew.Data))
	if err != nil {
		t.Fatalf("downscaled image not decodable: %v", err)
	}
	if max(cfg.Width, cfg.Height) > mobilePreviewMaxImageDim {
		t.Fatalf("downscaled dim %dx%d exceeds %d", cfg.Width, cfg.Height, mobilePreviewMaxImageDim)
	}
	if len(gotNew.Data) >= len(newPNG) {
		t.Fatalf("downscaled payload (%d bytes) not smaller than original (%d bytes)", len(gotNew.Data), len(newPNG))
	}
	if got := f.diffSpy.opts(); got.MaxImageDim != mobilePreviewMaxImageDim || got.Force {
		t.Fatalf("unexpected diff opts: MaxImageDim=%d Force=%v", got.MaxImageDim, got.Force)
	}

	// Force=true requests full original bytes (MaxImageDim=0).
	a.ShowFile(s.Target, File{Path: "hero.png"}, Options{Force: true})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Image == nil || s.Diff.Image.New == nil {
		t.Fatalf("expected forced image diff, got %+v", s.Diff)
	}
	if !bytes.Equal(s.Diff.Image.New.Data, newPNG) {
		t.Fatalf("Force=true did not return exact original bytes (got %d, want %d)", len(s.Diff.Image.New.Data), len(newPNG))
	}
	if got := f.diffSpy.opts(); got.MaxImageDim != 0 || !got.Force {
		t.Fatalf("unexpected forced diff opts: MaxImageDim=%d Force=%v", got.MaxImageDim, got.Force)
	}
}

func TestCompactRenamedFilePassesKnownStatusAndOldPath(t *testing.T) {
	f := newCompactFixture(t)
	body := "line 1\nline 2\nline 3\nline 4\nline 5\n"
	f.put("old_name.txt", []byte(body))
	f.git("add", "old_name.txt")
	f.git("commit", "-m", "add old_name.txt")

	if err := os.Remove(filepath.Join(f.repo, "old_name.txt")); err != nil {
		t.Fatal(err)
	}
	f.put("new_name.txt", []byte("line 1\nline 2 modified\nline 3\nline 4\nline 5\n"))
	f.git("add", "old_name.txt", "new_name.txt")

	s := f.reload(t)
	a := f.Actions()

	// Working-copy staged rename must NOT pass cached KnownStatus/KnownOldPath from s.Changes.
	a.ShowFile(s.Target, File{Path: "new_name.txt", Staged: true}, Options{})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Path != "new_name.txt" || len(s.Diff.Hunks) == 0 {
		t.Fatalf("expected rename diff with hunks, got %+v", s.Diff)
	}
	if got := f.diffSpy.opts(); got.KnownStatus != "" || got.KnownOldPath != "" {
		t.Fatalf("working-copy KnownStatus=%q KnownOldPath=%q, want empty (fresh git status)", got.KnownStatus, got.KnownOldPath)
	}

	// Commit rename and verify history diff passes KnownStatus/KnownOldPath from s.CommitFiles.
	f.git("commit", "-m", "rename old_name to new_name")
	s = f.reload(t)
	a.History(s.Target, false)
	s = idle(t, f.Controller, false)
	hash := s.Graph[0].Hash
	a.Detail(s.Target, hash)
	s = idle(t, f.Controller, false)
	a.ShowFile(s.Target, File{Path: "new_name.txt", Commit: hash}, Options{})
	s = idle(t, f.Controller, false)
	if s.Diff == nil || s.Diff.Path != "new_name.txt" || len(s.Diff.Hunks) == 0 {
		t.Fatalf("expected commit rename diff with hunks, got %+v", s.Diff)
	}
	if got := f.histSpy.opts(); got.KnownStatus != "R" || got.KnownOldPath != "old_name.txt" {
		t.Fatalf("history KnownStatus=%q KnownOldPath=%q, want R / old_name.txt", got.KnownStatus, got.KnownOldPath)
	}
}

func TestWorkingTreeDiffIgnoresStaleCachedUntrackedStatus(t *testing.T) {
	f := newCompactFixture(t)

	// Start with an untracked file in initial review (cached status "?").
	f.put("evolving.txt", []byte("line1\nline2\n"))
	s := f.reload(t)

	// Externally stage it and modify on disk without refreshing Mobile.
	f.git("add", "evolving.txt")
	f.put("evolving.txt", []byte("line1\nline2-modified\n"))

	a := f.Actions()
	a.ShowFile(s.Target, File{Path: "evolving.txt"}, Options{})
	s = idle(t, f.Controller, false)
	if got := f.diffSpy.opts(); got.KnownStatus != "" || got.KnownOldPath != "" {
		t.Fatalf("working-tree ShowFile passed cached KnownStatus=%q KnownOldPath=%q, want empty", got.KnownStatus, got.KnownOldPath)
	}
	if s.Diff == nil {
		t.Fatal("expected working-tree diff, got nil")
	}
	if s.Diff.Status != "M" {
		t.Fatalf("diff Status = %q, want %q (working-tree modification against index, not untracked)", s.Diff.Status, "M")
	}
	var sawDel, sawAdd bool
	for _, h := range s.Diff.Hunks {
		for _, ln := range h.Lines {
			if ln.Kind == model.DiffDeletion && ln.Text == "line2" {
				sawDel = true
			}
			if ln.Kind == model.DiffAddition && ln.Text == "line2-modified" {
				sawAdd = true
			}
		}
	}
	if !sawDel || !sawAdd {
		t.Fatalf("expected index-vs-worktree modification hunk (-line2/+line2-modified), got %+v", s.Diff.Hunks)
	}
}
