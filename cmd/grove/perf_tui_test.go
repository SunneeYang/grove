package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/model"
)

func setTestRenderer(tb testing.TB, dark bool, profile termenv.Profile) {
	tb.Helper()
	previous := lipgloss.DefaultRenderer()
	tb.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	r := lipgloss.NewRenderer(io.Discard)
	r.SetHasDarkBackground(dark)
	r.SetColorProfile(profile)
	lipgloss.SetDefaultRenderer(r)
}

func perfPNGBytes(tb testing.TB, w, h int, delta bool) []byte {
	tb.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		row := img.Pix[y*img.Stride:]
		for x := range w {
			off := x * 4
			r := uint8((x * 255) / max(1, w-1))
			g := uint8((y * 255) / max(1, h-1))
			b := uint8((x + y) & 0xff)
			a := uint8(255)
			if x < 4 && y < 4 {
				r, g, b, a = 0, 0, 0, 0
			} else if delta && x >= w/4 && x < w/4+16 && y >= h/4 && y < h/4+16 {
				r ^= 0xff
			}
			row[off], row[off+1], row[off+2], row[off+3] = r, g, b, a
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func TestPerfTUIImageThumbnailCacheAndANSI(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	setTestRenderer(t, true, termenv.TrueColor)
	clearImageThumbnailCache()

	// Odd height (7) verifies both full pairs and bottom odd-row checkerboard padding.
	img := image.NewNRGBA(image.Rect(0, 0, 12, 7))
	for y := range 7 {
		for x := range 12 {
			switch {
			case x < 4 && y < 4:
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0}) // transparent -> checkerboard
			case x >= 8 && y < 2:
				img.SetNRGBA(x, y, color.NRGBA{R: 100, G: 150, B: 200, A: 128}) // semi-transparent
			default:
				img.SetNRGBA(x, y, color.NRGBA{R: 240, G: 20, B: 40, A: 255}) // opaque
			}
		}
	}

	before := imageThumbCache.rebuilds.Load()
	dark1 := imageThumbnail(img, 12, 4)
	if len(dark1) != 4 {
		t.Fatalf("thumbnail rows = %d, want 4", len(dark1))
	}
	if got := imageThumbCache.rebuilds.Load(); got != before+1 {
		t.Fatalf("cold rebuild count = %d, want %d", got, before+1)
	}
	for y, row := range dark1 {
		if plain := ansi.Strip(row); plain != strings.Repeat("▀", 12) {
			t.Fatalf("row %d stripped = %q, want 12 half-blocks", y, plain)
		}
		if !strings.HasSuffix(row, "\x1b[0m") || !strings.Contains(row, "38;2;") || !strings.Contains(row, "48;2;") {
			t.Fatalf("row %d missing expected TrueColor ANSI / reset: %q", y, row)
		}
	}

	// Verify dark checkerboard parity on transparent cells and opaque/odd-row pixels.
	row0 := glyphStyles(dark1[0])
	if row0[0].fg != "29;31;37" || row0[2].fg != "38;41;50" {
		t.Fatalf("dark checkerboard top row fg = %q / %q, want 29;31;37 / 38;41;50", row0[0].fg, row0[2].fg)
	}
	if row0[4].fg != "240;20;40" || row0[4].bg != "240;20;40" {
		t.Fatalf("opaque cell style = %+v, want fg/bg 240;20;40", row0[4])
	}
	row1 := glyphStyles(dark1[1])
	if row1[0].fg != "38;41;50" || row1[2].fg != "29;31;37" {
		t.Fatalf("dark checkerboard second tile row fg = %q / %q, want 38;41;50 / 29;31;37", row1[0].fg, row1[2].fg)
	}
	row3 := glyphStyles(dark1[3])
	if row3[0].fg != "240;20;40" || row3[0].bg != "38;41;50" {
		t.Fatalf("odd bottom row style = %+v, want fg=240;20;40 bg=38;41;50", row3[0])
	}

	// Second call hits cache with identical slice backing array and 0 rebuilds.
	dark2 := imageThumbnail(img, 12, 4)
	if got := imageThumbCache.rebuilds.Load(); got != before+1 {
		t.Fatalf("cache hit triggered rebuild: %d -> %d", before+1, got)
	}
	if len(dark2) != len(dark1) || &dark2[0] != &dark1[0] {
		t.Fatal("cache hit did not return identical cached slice")
	}

	// Light mode uses a separate cache entry and light checkerboard colors.
	setTestRenderer(t, false, termenv.TrueColor)
	light1 := imageThumbnail(img, 12, 4)
	if got := imageThumbCache.rebuilds.Load(); got != before+2 {
		t.Fatalf("light mode rebuild count = %d, want %d", got, before+2)
	}
	lightRow0 := glyphStyles(light1[0])
	if lightRow0[0].fg != "236;238;241" || lightRow0[2].fg != "223;226;231" {
		t.Fatalf("light checkerboard top row fg = %q / %q, want 236;238;241 / 223;226;231", lightRow0[0].fg, lightRow0[2].fg)
	}
	light2 := imageThumbnail(img, 12, 4)
	if got := imageThumbCache.rebuilds.Load(); got != before+2 || &light2[0] != &light1[0] {
		t.Fatal("light mode cache hit failed")
	}

	// Exercise parallel decodeImagePreviews across NRGBA (PNG), RGBA, and YCbCr (JPEG).
	rgbaImg := image.NewRGBA(image.Rect(0, 0, 320, 160))
	for y := range 160 {
		for x := range 320 {
			rgbaImg.SetRGBA(x, y, color.RGBA{R: 120, G: 60, B: 30, A: 200})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, rgbaImg, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	oldPNG := perfPNGBytes(t, 320, 160, false)
	diffPNG := perfPNGBytes(t, 320, 160, true)
	decoded := decodeImagePreviews(t.Context(), &model.ImageDiff{
		Old:     &model.ImageSide{Data: oldPNG, Format: "png", Width: 320, Height: 160},
		New:     &model.ImageSide{Data: jpgBuf.Bytes(), Format: "jpeg", Width: 320, Height: 160},
		DiffPNG: diffPNG,
	})
	if decoded.old == nil || decoded.next == nil || decoded.pixels == nil {
		t.Fatalf("parallel decodeImagePreviews returned nil side: %+v", decoded)
	}
	if decoded.old.Bounds().Dx() != 256 || decoded.next.Bounds().Dx() != 256 || decoded.pixels.Bounds().Dx() != 256 {
		t.Fatalf("unexpected downscaled widths: old=%v new=%v pixels=%v", decoded.old.Bounds(), decoded.next.Bounds(), decoded.pixels.Bounds())
	}
	// Verify *image.RGBA fast path in imageThumbnail matches non-premultiplied expectation.
	rgbaThumb := imageThumbnail(rgbaImg, 16, 8)
	if len(rgbaThumb) != 4 || ansi.Strip(rgbaThumb[0]) != strings.Repeat("▀", 16) {
		t.Fatalf("RGBA thumbnail geometry unexpected: rows=%d", len(rgbaThumb))
	}
}

func TestPerfTUIImageAndCSVPreview(t *testing.T) {
	receive := func(t *testing.T, ch <-chan tea.Msg) tea.Msg {
		t.Helper()
		select {
		case msg := <-ch:
			return msg
		case <-time.After(10 * time.Second):
			t.Fatal("patch command did not finish")
			return nil
		}
	}

	t.Run("image", func(t *testing.T) {
		w := newTestWorkspace(t)
		t.Setenv("NO_COLOR", "")
		setTestRenderer(t, true, termenv.TrueColor)
		clearImageThumbnailCache()

		oldPNG := perfPNGBytes(t, 256, 256, false)
		newPNG := perfPNGBytes(t, 256, 256, true)
		writeFile(t, w.clean, "sprite.png", string(oldPNG))
		if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"sprite.png"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Base sprite"}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, w.clean, "sprite.png", string(newPNG))

		m := v24DiffApp(t, "sprite.png")
		m.cfg, m.svc = w.cfg, w.svc
		m.active.repo.Path = w.clean
		batch := m.loadPatch(false)().(tea.BatchMsg)
		finalCh := make(chan tea.Msg, 1)
		previewCh := make(chan tea.Msg, 1)
		go func() { finalCh <- batch[0]() }()
		go func() { previewCh <- batch[1]() }()

		first, ok := receive(t, previewCh).(patchPreviewMsg)
		if !ok {
			t.Fatalf("expected patchPreviewMsg for image, got %T", first)
		}
		if first.patch.Kind != model.DiffKindImage || first.patch.Image == nil || first.patch.Image.Old == nil || first.patch.Image.New == nil {
			t.Fatalf("image preview missing sides: %+v", first.patch)
		}
		if len(first.patch.Image.DiffPNG) != 0 || first.patch.Image.TotalPixels != 0 {
			t.Fatalf("image preview already had Phase 2 pixel diff: %+v", first.patch.Image)
		}
		if first.images.old == nil || first.images.next == nil || first.images.pixels != nil {
			t.Fatalf("image preview did not decode Old/New before comparePixels: %+v", first.images)
		}

		m.Update(first)
		if !m.stage.enhancing || m.stage.patchBusy || !m.stage.showImage() {
			t.Fatalf("image preview state unexpected: enhancing=%v busy=%v show=%v", m.stage.enhancing, m.stage.patchBusy, m.stage.showImage())
		}
		rendered := strings.Join(m.patchLines(80, 20), "\n")
		assertContains(t, ansi.Strip(rendered), "⋯", "OLD", "NEW", "▀")
		assertContains(t, rendered, "38;2;", "48;2;")
		prevOld, prevNew := m.stage.images.old, m.stage.images.next

		last, ok := receive(t, finalCh).(patchMsg)
		if !ok || last.err != nil {
			t.Fatalf("final image patch failed: %+v", last)
		}
		m.Update(last)
		if m.stage.enhancing || m.stage.previewApplied {
			t.Fatal("final image patch did not clear enhancing state")
		}
		if m.stage.patch.Image.TotalPixels != 256*256 || m.stage.patch.Image.ChangedPixels == 0 || m.stage.images.pixels == nil {
			t.Fatalf("final image diff incomplete: %+v / %+v", m.stage.patch.Image, m.stage.images)
		}
		if m.stage.images.old != prevOld || m.stage.images.next != prevNew {
			t.Fatal("Phase 2 replaced Phase 1 decoded Old/New preview pointers")
		}
		keys(t, m, "v")
		assertContains(t, ansi.Strip(strings.Join(m.patchLines(80, 20), "\n")), "PIXEL DIFF", "▀")
	})

	t.Run("csv", func(t *testing.T) {
		w := newTestWorkspace(t)
		oldCSV := "id,name,val\n1,Blade,10\n2,Staff,20\n"
		newCSV := "id,name,val\n1,Sword,10\n2,Staff,20\n"
		writeFile(t, w.clean, "items.csv", oldCSV)
		if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"items.csv"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Base CSV"}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, w.clean, "items.csv", newCSV)

		m := v24DiffApp(t, "items.csv")
		m.cfg, m.svc = w.cfg, w.svc
		m.active.repo.Path = w.clean
		batch := m.loadPatch(false)().(tea.BatchMsg)
		finalCh := make(chan tea.Msg, 1)
		previewCh := make(chan tea.Msg, 1)
		go func() { finalCh <- batch[0]() }()
		go func() { previewCh <- batch[1]() }()

		first, ok := receive(t, previewCh).(patchPreviewMsg)
		if !ok {
			t.Fatalf("expected patchPreviewMsg for CSV, got %T", first)
		}
		if first.patch.Kind != model.DiffKindTable || first.patch.Table == nil || len(first.patch.Hunks) != 0 {
			t.Fatalf("CSV preview unexpected: kind=%v table=%v hunks=%d", first.patch.Kind, first.patch.Table != nil, len(first.patch.Hunks))
		}

		m.Update(first)
		if !m.stage.enhancing || m.stage.patchBusy || !m.stage.showTable() || len(m.stage.tableRows) != 1 {
			t.Fatalf("CSV preview did not populate table immediately: enhancing=%v busy=%v rows=%d", m.stage.enhancing, m.stage.patchBusy, len(m.stage.tableRows))
		}
		plain := ansi.Strip(strings.Join(m.patchLines(90, 16), "\n"))
		assertContains(t, plain, "⋯", "Blade → Sword", "Row 1/1")

		// User interacts with table during Phase 1; Phase 2 must not flash or reset cursor/toggles.
		keys(t, m, "d", "j")
		if m.stage.changedOnly || len(m.stage.tableRows) != 2 || m.stage.tableCursor != 1 {
			t.Fatalf("table interaction during preview failed: changedOnly=%v rows=%d cursor=%d", m.stage.changedOnly, len(m.stage.tableRows), m.stage.tableCursor)
		}

		last, ok := receive(t, finalCh).(patchMsg)
		if !ok || last.err != nil {
			t.Fatalf("final CSV patch failed: %+v", last)
		}
		m.Update(last)
		if m.stage.enhancing || !m.stage.hasRawTable() {
			t.Fatalf("final CSV patch did not add raw hunks: enhancing=%v hasRaw=%v", m.stage.enhancing, m.stage.hasRawTable())
		}
		if m.stage.changedOnly || len(m.stage.tableRows) != 2 || m.stage.tableCursor != 1 {
			t.Fatalf("final CSV patch reset user table viewport: changedOnly=%v rows=%d cursor=%d", m.stage.changedOnly, len(m.stage.tableRows), m.stage.tableCursor)
		}
	})
}

func TestPerfTUICommitDiffCacheHit(t *testing.T) {
	w := newTestWorkspace(t)
	t.Setenv("NO_COLOR", "")
	setTestRenderer(t, true, termenv.TrueColor)

	// Add a commit with two text files and one image file.
	writeFile(t, w.clean, "a.go", "package baseline\n\nconst Alpha = 1\n")
	writeFile(t, w.clean, "b.go", "package baseline\n\nconst Beta = 2\n")
	writeFile(t, w.clean, "icon.png", string(perfPNGBytes(t, 32, 32, false)))
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"a.go", "b.go", "icon.png"}); err != nil {
		t.Fatal(err)
	}
	commitHash, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Add a, b, and icon"})
	if err != nil {
		t.Fatal(err)
	}

	// Install a git wrapper shim on PATH to count every git subprocess spawned after setup.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	logPath := filepath.Join(shimDir, "git.log")
	t.Setenv("GROVE_TUI_TEST_GIT", realGit)
	t.Setenv("GROVE_TUI_TEST_GIT_LOG", logPath)
	shimScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$GROVE_TUI_TEST_GIT_LOG\"\nexec \"$GROVE_TUI_TEST_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shimScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	readGitLogs := func() []string {
		t.Helper()
		raw, err := os.ReadFile(logPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return nil
		}
		return strings.Split(trimmed, "\n")
	}

	// Recreate services after installing shim so runner resolves our counting git binary.
	svc := groveapp.NewServices(w.cfg, nil)
	t.Cleanup(svc.Close)
	m := newApp(t.Context(), w.cfg, svc, nil, "")
	m.busy, m.toastTimer = "", nil
	m.active = repoRow{repo: &model.RepoSummary{Path: w.clean, Name: "clean-repo", HeadSHA: commitHash}}
	m.focus, m.width, m.height = paneStage, 120, 36
	m.stage.mode, m.stage.focus, m.stage.flat = stageCommits, stageFiles, true
	m.stage.commits = []model.CommitItem{{Hash: commitHash, ShortHash: commitHash[:7], Subject: "Add a, b, and icon"}}
	m.stage.cursor = 0
	drain(t, m, m.inspect())

	selectCommitFile := func(name string) tea.Cmd {
		t.Helper()
		rows := m.stage.fileRows()
		idx := slices.IndexFunc(rows, func(r stageFileRow) bool {
			return r.file >= 0 && m.stage.files[r.file].Path == name
		})
		if idx < 0 {
			t.Fatalf("commit file %q not found in %+v", name, m.stage.files)
		}
		m.stage.fileCursor = idx
		return m.loadPatch(false)
	}

	// Warm a.go, b.go, and icon.png into stageState.diffCache.
	drain(t, m, selectCommitFile("a.go"))
	drain(t, m, selectCommitFile("b.go"))
	drain(t, m, selectCommitFile("icon.png"))
	if m.stage.images.next == nil {
		t.Fatal("expected icon.png commit diff to decode image preview")
	}

	// Switching A -> B -> icon -> A must hit diffCache synchronously with zero git subprocesses.
	callsBefore := len(readGitLogs())
	for _, want := range []string{"a.go", "b.go", "icon.png", "a.go"} {
		if cmd := selectCommitFile(want); cmd != nil {
			t.Fatalf("selecting cached commit file %q returned async cmd, want nil", want)
		}
		if m.stage.patchBusy || m.stage.patch.Path != want {
			t.Fatalf("cache hit for %q left busy=%v path=%q", want, m.stage.patchBusy, m.stage.patch.Path)
		}
		if want == "icon.png" && m.stage.images.next == nil {
			t.Fatal("cached image diff lost decoded imagePreviews")
		}
	}
	if callsAfter := len(readGitLogs()); callsAfter != callsBefore {
		t.Fatalf("A -> B -> icon -> A cache hits spawned %d git subprocesses, want 0:\n%s",
			callsAfter-callsBefore, strings.Join(readGitLogs()[callsBefore:], "\n"))
	}

	// Working-tree loadPatch with KnownStatus skips redundant pre-diff git status.
	writeFile(t, w.clean, "a.go", "package baseline\n\nconst Alpha = 99\n")
	m.stage.mode = stageChanges
	m.stage.allFiles = []model.FileChange{{Path: "a.go", Status: "M"}}
	m.stage.files = []model.FileChange{{Path: "a.go", Status: "M"}}
	m.stage.fileCursor = 1
	beforeWT := len(readGitLogs())
	drain(t, m, m.loadPatch(false))
	for _, line := range readGitLogs()[beforeWT:] {
		if strings.Contains(line, " status ") || strings.Contains(line, "--name-status") {
			t.Fatalf("working-tree loadPatch with KnownStatus ran redundant status command: %q", line)
		}
	}

	// Bounded LRU eviction: 16-entry cap, 16 MiB byte budget, and config-limit invalidation.
	c := groveapp.NewDiffCache[imagePreviews](groveapp.DiffCacheMaxEntries, groveapp.DiffCacheMaxBytes)
	for i := range groveapp.DiffCacheMaxEntries + 1 {
		k := groveapp.MakeDiffCacheKey(w.clean, "commits", commitHash, "", "", fmt.Sprintf("f%02d.go", i), false, "", nil, false, false)
		c.Put(k, &model.FileDiff{Path: k.Path, Hunks: []model.DiffHunk{{Header: "@@ -1 +1 @@"}}}, imagePreviews{})
	}
	if c.Len() != groveapp.DiffCacheMaxEntries {
		t.Fatalf("diffCache len = %d, want %d", c.Len(), groveapp.DiffCacheMaxEntries)
	}
	if _, ok := c.Get(groveapp.MakeDiffCacheKey(w.clean, "commits", commitHash, "", "", "f00.go", false, "", nil, false, false)); ok {
		t.Fatal("diffCache did not evict oldest entry past 16-entry cap")
	}
	big1 := groveapp.MakeDiffCacheKey(w.clean, "commits", commitHash, "", "", "big1.txt", false, "", nil, false, false)
	big2 := groveapp.MakeDiffCacheKey(w.clean, "commits", commitHash, "", "", "big2.txt", false, "", nil, false, false)
	c.Put(big1, &model.FileDiff{Path: "big1.txt", OldLines: []string{strings.Repeat("x", 10<<20)}}, imagePreviews{})
	c.Put(big2, &model.FileDiff{Path: "big2.txt", OldLines: []string{strings.Repeat("y", 10<<20)}}, imagePreviews{})
	if _, ok := c.Get(big1); ok {
		t.Fatal("diffCache did not evict first oversized entry to stay within 16 MiB budget")
	}
	if _, ok := c.Get(big2); !ok || c.Bytes() > groveapp.DiffCacheMaxBytes {
		t.Fatalf("diffCache byte budget state unexpected: ok=%v bytes=%d", ok, c.Bytes())
	}
	c.SyncLimits(config.DiffConfig{MaxFileBytes: 1234, MaxFileLines: 56})
	if c.Len() != 0 || c.Bytes() != 0 {
		t.Fatalf("SyncLimits did not clear diffCache: len=%d bytes=%d", c.Len(), c.Bytes())
	}

	// Repo switch via resetStage clears stage diffCache.
	m.resetStage()
	if m.stage.diffCache.Len() != 0 {
		t.Fatal("resetStage did not clear stage diffCache")
	}
}

func TestPerfTUITableMetaAndGridCache(t *testing.T) {
	m := v24DiffApp(t, "big.csv")
	cols := make([]model.TableColumn, 12)
	cols[0] = model.TableColumn{Name: "id"}
	for i := 1; i < len(cols); i++ {
		cols[i] = model.TableColumn{Name: fmt.Sprintf("col%d", i)}
	}
	rows := make([]model.TableRow, 200)
	for r := range rows {
		cells := make([]model.TableCell, len(cols))
		cells[0] = model.TableCell{Old: fmt.Sprintf("%d", r), New: fmt.Sprintf("%d", r)}
		for c := 1; c < len(cols); c++ {
			v := fmt.Sprintf("v-%d-%d", r, c)
			cells[c] = model.TableCell{Old: v, New: v}
		}
		status := "="
		if r%10 == 0 {
			status = "M"
			cells[2] = model.TableCell{Old: "old", New: "new", Changed: true}
		}
		rows[r] = model.TableRow{Key: fmt.Sprintf("%d", r), Status: status, Cells: cells}
	}
	v24SetPatch(m, model.FileDiff{
		Kind: model.DiffKindTable,
		Table: &model.TableDiff{Sheets: []model.TableSheetDiff{{
			Name: "Table", KeyColumn: "id", Status: "M", Modified: 20, Columns: cols, Rows: rows,
		}}},
	})
	_ = m.patchLines(100, 20)
	if !m.stage.gridValid || m.stage.metaChangedCols != 1 || m.stage.metaTotalCols != 11 {
		t.Fatalf("table cache not populated: gridValid=%v chg=%d total=%d", m.stage.gridValid, m.stage.metaChangedCols, m.stage.metaTotalCols)
	}
	prevGrid := m.stage.gridCache
	keys(t, m, "j", "j")
	_ = m.patchLines(100, 20)
	if !m.stage.gridValid || len(m.stage.gridCache.colW) != len(prevGrid.colW) || &m.stage.gridCache.colW[0] != &prevGrid.colW[0] {
		t.Fatal("vertical scroll rebuilt cached tableGrid")
	}
	// Mutating KeyColumn directly invalidates meta and grid caches.
	m.stage.patch.Table.Sheets[0].KeyColumn = "col1"
	_ = m.patchLines(100, 20)
	if m.stage.metaKeyCol != "col1" || m.stage.gridKeyCol != "col1" {
		t.Fatalf("mutated KeyColumn did not refresh caches: meta=%q grid=%q", m.stage.metaKeyCol, m.stage.gridKeyCol)
	}
}

func BenchmarkTUIImageThumbnail(b *testing.B) {
	b.Setenv("NO_COLOR", "")
	setTestRenderer(b, true, termenv.TrueColor)
	// 200x128 scales to exactly 100x64 pixels = 100x32 terminal half-block cells.
	img := image.NewNRGBA(image.Rect(0, 0, 200, 128))
	for y := range 128 {
		row := img.Pix[y*img.Stride:]
		for x := range 200 {
			off := x * 4
			row[off], row[off+1], row[off+2], row[off+3] = uint8(x), uint8(y*2), uint8((x+y)/2), 255
		}
	}
	bounds := img.Bounds()
	w, h := scaledImageSize(bounds.Dx(), bounds.Dy(), 100, 32*2)
	if w != 100 || h != 64 {
		b.Fatalf("scaled size = %dx%d, want 100x64", w, h)
	}

	b.Run("Cold", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			rows := renderImageThumbnail(img, bounds, w, h, true)
			if len(rows) == 0 {
				b.Fatal("empty thumbnail")
			}
		}
	})

	b.Run("Cached", func(b *testing.B) {
		clearImageThumbnailCache()
		_ = imageThumbnail(img, 100, 32)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			rows := imageThumbnail(img, 100, 32)
			if len(rows) == 0 {
				b.Fatal("empty thumbnail")
			}
		}
	})
}

func BenchmarkTUIDecodeImagePreviews2K(b *testing.B) {
	b.Setenv("NO_COLOR", "")
	setTestRenderer(b, true, termenv.TrueColor)
	oldPNG := perfPNGBytes(b, 2048, 2048, false)
	newPNG := perfPNGBytes(b, 2048, 2048, true)
	diffPNG := perfPNGBytes(b, 2048, 2048, true)
	imgDiff := &model.ImageDiff{
		Old:     &model.ImageSide{Data: oldPNG, Format: "png", Width: 2048, Height: 2048, ByteSize: int64(len(oldPNG))},
		New:     &model.ImageSide{Data: newPNG, Format: "png", Width: 2048, Height: 2048, ByteSize: int64(len(newPNG))},
		DiffPNG: diffPNG,
	}
	ctx := b.Context()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out := decodeImagePreviews(ctx, imgDiff)
		if out.old == nil || out.next == nil || out.pixels == nil {
			b.Fatal("decodeImagePreviews returned incomplete preview")
		}
	}
}

func benchStageRepo(b *testing.B) (*config.Config, *groveapp.Services, string, string) {
	b.Helper()
	b.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	b.Setenv("GIT_AUTHOR_DATE", "2000-01-01T00:00:00Z")
	b.Setenv("GIT_COMMITTER_DATE", "2000-01-01T00:00:00Z")
	b.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	repo := filepath.Join(root, "bench-repo")
	for _, dir := range []string{".git/objects", ".git/refs/heads"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
			b.Fatal(err)
		}
	}
	write := func(name, content string) {
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	write(".git/HEAD", "ref: refs/heads/main\n")
	write(".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove Bench\n\temail = bench@example.invalid\n")
	var src strings.Builder
	src.WriteString("package bench\n\n")
	for i := range 80 {
		fmt.Fprintf(&src, "func Fn%02d(x int) int { return x + %d }\n", i, i)
	}
	write("app.go", src.String())
	write("other.go", "package bench\n\nconst Other = 1\n")

	cfg := config.Default()
	cfg.Roots = []string{root}
	svc := groveapp.NewServices(cfg, nil)
	b.Cleanup(svc.Close)
	if err := svc.Diff.StageFiles(b.Context(), repo, []string{"app.go", "other.go"}); err != nil {
		b.Fatal(err)
	}
	commitHash, err := svc.Diff.Commit(b.Context(), repo, diff.CommitOptions{Message: "Bench commit"})
	if err != nil {
		b.Fatal(err)
	}
	modified := strings.Replace(src.String(), "return x + 10", "return x + 99", 1)
	write("app.go", modified)
	return cfg, svc, repo, commitHash
}

func BenchmarkTUIStageDiffLoad(b *testing.B) {
	cfg, svc, repo, commitHash := benchStageRepo(b)

	b.Run("WorkingTreeKnownStatus", func(b *testing.B) {
		m := newApp(context.Background(), cfg, svc, nil, "")
		m.busy, m.toastTimer = "", nil
		m.active = repoRow{repo: &model.RepoSummary{Path: repo, Name: "bench-repo", HeadSHA: commitHash}}
		m.stage.mode, m.stage.flat = stageChanges, true
		m.stage.files = []model.FileChange{{Path: "app.go", Status: "M"}}
		m.stage.fileCursor = 1
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			batch := m.loadPatch(false)().(tea.BatchMsg)
			msg := batch[0]().(patchMsg)
			if msg.err != nil {
				b.Fatal(msg.err)
			}
			m.applyPatch(msg)
		}
	})

	b.Run("CommitDiffCacheHit", func(b *testing.B) {
		m := newApp(context.Background(), cfg, svc, nil, "")
		m.busy, m.toastTimer = "", nil
		m.active = repoRow{repo: &model.RepoSummary{Path: repo, Name: "bench-repo", HeadSHA: commitHash}}
		m.stage.mode, m.stage.flat = stageCommits, true
		m.stage.commits = []model.CommitItem{{Hash: commitHash, ShortHash: commitHash[:7]}}
		m.stage.files = []model.FileChange{{Path: "app.go", Status: "A"}, {Path: "other.go", Status: "A"}}
		// Warm both files into diffCache.
		for _, cursor := range []int{0, 1} {
			m.stage.fileCursor = cursor
			batch := m.loadPatch(false)().(tea.BatchMsg)
			msg := batch[0]().(patchMsg)
			if msg.err != nil {
				b.Fatal(msg.err)
			}
			m.applyPatch(msg)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; b.Loop(); i++ {
			m.stage.fileCursor = i & 1
			if cmd := m.loadPatch(false); cmd != nil {
				b.Fatal("expected synchronous commit diffCache hit")
			}
		}
	})
}
