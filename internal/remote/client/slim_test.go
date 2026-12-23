package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

type countingConn struct {
	net.Conn
	readBytes  atomic.Int64
	writeBytes atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.readBytes.Add(int64(n))
	}
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	// Account before writing so synchronous net.Pipe readers cannot unblock and
	// inspect writeBytes before the writer goroutine updates the counter.
	c.writeBytes.Add(int64(len(p)))
	n, err := c.Conn.Write(p)
	if n < len(p) {
		c.writeBytes.Add(int64(n - len(p)))
	}
	return n, err
}

func makeNoisyPNG(t *testing.T, w, h int, seed uint32) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	state := seed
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
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestPNG(t *testing.T, w, h int, a, b color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if x < w/2 {
				img.SetRGBA(x, y, a)
			} else {
				img.SetRGBA(x, y, b)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func writeBytes(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type slimEnv struct {
	root      string
	repo      string
	localSvc  *app.Services
	remoteSvc *app.Services
	sess      *client.Session
	wire      *countingConn
}

func newSlimEnv(t *testing.T) slimEnv {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "repo")
	initTestRepo(t, repo)

	cfg := config.Default()
	cfg.Roots = []string{root}
	localSvc := app.NewServices(cfg, eventbus.New())
	h, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    localSvc,
		LockedRoots: true,
		ServerName:  "slim-host",
	})
	if err != nil {
		localSvc.Close()
		t.Fatal(err)
	}

	cClient, cServer := net.Pipe()
	wire := &countingConn{Conn: cClient}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = h.ServeConn(t.Context(), cServer)
	}()

	rpcConn := rpc.NewConn(wire)
	sess, remoteSvc, err := client.NewServices(rpcConn, client.ClientOptions{
		HostID:   "slim-1",
		HostName: "Slim Host",
		HostKind: app.HostKindPeer,
	})
	if err != nil {
		_ = h.Close()
		localSvc.Close()
		t.Fatalf("NewServices: %v", err)
	}
	t.Cleanup(func() {
		remoteSvc.Close()
		_ = h.Close()
		<-serveDone
		localSvc.Close()
	})
	return slimEnv{
		root:      root,
		repo:      repo,
		localSvc:  localSvc,
		remoteSvc: remoteSvc,
		sess:      sess,
		wire:      wire,
	}
}

func TestSlimWireDiffHydrationAndWireReduction(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	caps := env.sess.Hello().Capabilities
	if !slices.Contains(caps, rpc.CapabilityDeflate) || !slices.Contains(caps, rpc.CapabilitySlimWire) {
		t.Fatalf("expected deflate + slim_wire_v2 capabilities, got %v", caps)
	}
	if !env.sess.Conn().DeflateEnabled() {
		t.Fatal("expected client Conn.DeflateEnabled() == true")
	}

	// Modify large.go (562 lines) for unstaged diff, commit diff, range diff, and stash diff.
	origBytes, err := os.ReadFile(filepath.Join(env.repo, "large.go"))
	if err != nil {
		t.Fatal(err)
	}
	mod1 := strings.Replace(string(origBytes), "var number = 100", "var number = 200", 5)
	writeFile(t, env.repo, "large.go", mod1)

	beforeRead := env.wire.readBytes.Load()
	got, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "large.go", diff.DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("GetFileDiff: %v", err)
	}
	wireBytes := env.wire.readBytes.Load() - beforeRead

	if len(got.OldLines) < 500 || len(got.NewLines) < 500 {
		t.Fatalf("expected >= 500 lines, got %d/%d", len(got.OldLines), len(got.NewLines))
	}
	wantLocal, err := env.localSvc.Diff.GetFileDiff(ctx, env.repo, "large.go", diff.DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("local GetFileDiff: %v", err)
	}
	if !reflect.DeepEqual(got.OldTokens, wantLocal.OldTokens) || !reflect.DeepEqual(got.NewTokens, wantLocal.NewTokens) {
		t.Fatalf("hydrated tokens mismatch local: old=%d/%d new=%d/%d",
			len(got.OldTokens), len(wantLocal.OldTokens), len(got.NewTokens), len(wantLocal.NewTokens))
	}
	if len(got.NewTokens[0]) == 0 || got.NewTokens[0][0].Text == "" {
		t.Fatalf("expected non-empty hydrated highlight tokens on line 0, got %+v", got.NewTokens[0])
	}

	rawJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if wireBytes <= 0 || int64(len(rawJSON))/wireBytes < 10 {
		t.Fatalf("expected >10x wire reduction on 560-line Go diff: rawJSON=%d wireBytes=%d", len(rawJSON), wireBytes)
	}

	// Commit mod1 and verify History.GetCommitFileDiff, Diff.GetCommitFileDiff, Diff.GetRangeFileDiff, and Stash.GetFileDiff also hydrate tokens.
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"large.go"}); err != nil {
		t.Fatal(err)
	}
	commitHash, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "mod large.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		fn   func() (model.FileDiff, error)
	}{
		{"Diff.GetCommitFileDiff", func() (model.FileDiff, error) {
			return env.remoteSvc.Diff.GetCommitFileDiff(ctx, env.repo, commitHash, "large.go", diff.DiffOptions{Highlight: true})
		}},
		{"History.GetCommitFileDiff", func() (model.FileDiff, error) {
			return env.remoteSvc.History.GetCommitFileDiff(ctx, env.repo, commitHash, "large.go", diff.DiffOptions{Highlight: true})
		}},
		{"Diff.GetRangeFileDiff", func() (model.FileDiff, error) {
			return env.remoteSvc.Diff.GetRangeFileDiff(ctx, env.repo, commitHash+"~1", commitHash, "large.go", diff.DiffOptions{Highlight: true})
		}},
	} {
		d, err := tc.fn()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(d.OldTokens) < len(d.OldLines) || len(d.NewTokens) < len(d.NewLines) || len(d.NewTokens) == 0 {
			t.Fatalf("%s: tokens not hydrated: old=%d/%d new=%d/%d", tc.name, len(d.OldTokens), len(d.OldLines), len(d.NewTokens), len(d.NewLines))
		}
	}

	writeFile(t, env.repo, "large.go", strings.Replace(mod1, "var number = 200", "var number = 300", 1))
	if _, err := env.remoteSvc.Stash.Save(ctx, env.repo, stash.SaveOptions{Message: "wip"}); err != nil {
		t.Fatal(err)
	}
	stashDiff, err := env.remoteSvc.Stash.GetFileDiff(ctx, env.repo, "stash@{0}", "large.go", diff.DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("Stash.GetFileDiff: %v", err)
	}
	if len(stashDiff.OldTokens) < len(stashDiff.OldLines) || len(stashDiff.NewTokens) < len(stashDiff.NewLines) || len(stashDiff.NewTokens) == 0 {
		t.Fatalf("Stash.GetFileDiff tokens not hydrated: old=%d/%d new=%d/%d", len(stashDiff.OldTokens), len(stashDiff.OldLines), len(stashDiff.NewTokens), len(stashDiff.NewLines))
	}
}

func TestSlimStreamPreviewDedupImageAndCSV(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	png1 := makeTestPNG(t, 64, 64, color.RGBA{200, 10, 10, 255}, color.RGBA{10, 200, 10, 255})
	png2 := makeTestPNG(t, 64, 64, color.RGBA{200, 10, 10, 255}, color.RGBA{10, 10, 200, 255})
	csv1 := "id,name,score\n1,a,10\n2,b,20\n3,c,30\n"
	csv2 := "id,name,score\n1,a,10\n2,b,99\n3,c,30\n"

	writeBytes(t, env.repo, "img.png", png1)
	writeFile(t, env.repo, "sheet.csv", csv1)
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"img.png", "sheet.csv"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "add img and csv"}); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, env.repo, "img.png", png2)
	writeFile(t, env.repo, "sheet.csv", csv2)

	// 1. Image diff preview dedup + client merge.
	var imgPreview model.FileDiff
	var imgPreviews int
	imgFinal, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "img.png", diff.DiffOptions{
		SkipPixelDiff: false,
		PublishPreview: func(p model.FileDiff) {
			imgPreviews++
			imgPreview = p
		},
	})
	if err != nil {
		t.Fatalf("image GetFileDiff: %v", err)
	}
	if imgPreviews == 0 || imgPreview.Image == nil || len(imgPreview.Image.Old.Data) == 0 || len(imgPreview.Image.New.Data) == 0 {
		t.Fatalf("expected image preview with Old/New data, count=%d img=%+v", imgPreviews, imgPreview.Image)
	}
	if len(imgPreview.Image.DiffPNG) != 0 {
		t.Fatal("preview should arrive before pixel diff completes")
	}
	if imgFinal.Image == nil || imgFinal.Image.Old == nil || imgFinal.Image.New == nil {
		t.Fatalf("expected complete final image diff, got %+v", imgFinal.Image)
	}
	if !bytes.Equal(imgFinal.Image.Old.Data, png1) || !bytes.Equal(imgFinal.Image.New.Data, png2) {
		t.Fatalf("client did not merge preview Old/New image bytes: old=%d/%d new=%d/%d",
			len(imgFinal.Image.Old.Data), len(png1), len(imgFinal.Image.New.Data), len(png2))
	}
	if len(imgFinal.Image.DiffPNG) == 0 || imgFinal.Image.ChangedPixels == 0 {
		t.Fatalf("expected final image DiffPNG + ChangedPixels, got diffLen=%d changed=%d", len(imgFinal.Image.DiffPNG), imgFinal.Image.ChangedPixels)
	}

	// 2. CSV table preview dedup + client merge.
	var csvPreview model.FileDiff
	var csvPreviews int
	csvFinal, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "sheet.csv", diff.DiffOptions{
		Highlight: true,
		PublishPreview: func(p model.FileDiff) {
			csvPreviews++
			csvPreview = p
		},
	})
	if err != nil {
		t.Fatalf("csv GetFileDiff: %v", err)
	}
	if csvPreviews == 0 || csvPreview.Table == nil || len(csvPreview.Table.Sheets) != 1 {
		t.Fatalf("expected csv preview with Table, count=%d table=%+v", csvPreviews, csvPreview.Table)
	}
	if csvFinal.Table == nil || len(csvFinal.Table.Sheets) != 1 || csvFinal.Table.Sheets[0].Modified != 1 {
		t.Fatalf("client did not merge preview Table into final diff: %+v", csvFinal.Table)
	}
	if len(csvFinal.Hunks) == 0 {
		t.Fatal("expected Hunks in final csv diff")
	}
}

func TestSlimHistoryListCommitsGraphReconstruction(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	// Build a non-linear history (branch + merge) so graphs have multiple lanes and edges.
	if _, err := env.remoteSvc.Branch.CreateBranch(ctx, env.repo, "side", "", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.repo, "side.txt", "side work\n")
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"side.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "side feature commit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Branch.Switch(ctx, env.repo, "main"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.repo, "main.txt", "main work\n")
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"main.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "main progress commit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Branch.Merge(ctx, env.repo, "side", true); err != nil {
		t.Fatal(err)
	}

	// Unfiltered graph must exactly match local history.Service.
	unfilteredQuery := history.CommitQuery{Limit: 20}
	wantUnfiltered, err := env.localSvc.History.ListCommits(ctx, env.repo, unfilteredQuery)
	if err != nil {
		t.Fatal(err)
	}
	gotUnfiltered, err := env.remoteSvc.History.ListCommits(ctx, env.repo, unfilteredQuery)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotUnfiltered) != len(wantUnfiltered) || len(gotUnfiltered) < 4 {
		t.Fatalf("unfiltered count = %d, want %d", len(gotUnfiltered), len(wantUnfiltered))
	}
	for i := range wantUnfiltered {
		if !reflect.DeepEqual(gotUnfiltered[i].Graph, wantUnfiltered[i].Graph) {
			t.Fatalf("unfiltered commit %d graph mismatch:\ngot  %+v\nwant %+v", i, gotUnfiltered[i].Graph, wantUnfiltered[i].Graph)
		}
	}

	// Filtered graph (Search) must use BuildGraphFiltered and match local history.Service.
	filteredQuery := history.CommitQuery{Limit: 20, Search: "commit"}
	wantFiltered, err := env.localSvc.History.ListCommits(ctx, env.repo, filteredQuery)
	if err != nil {
		t.Fatal(err)
	}
	gotFiltered, err := env.remoteSvc.History.ListCommits(ctx, env.repo, filteredQuery)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotFiltered) != len(wantFiltered) || len(gotFiltered) == 0 {
		t.Fatalf("filtered count = %d, want %d", len(gotFiltered), len(wantFiltered))
	}
	for i := range wantFiltered {
		if !reflect.DeepEqual(gotFiltered[i].Graph, wantFiltered[i].Graph) {
			t.Fatalf("filtered commit %d graph mismatch:\ngot  %+v\nwant %+v", i, gotFiltered[i].Graph, wantFiltered[i].Graph)
		}
	}
}

func TestSlimLFSCheckDiffPresenceUploadCleanup(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	// 1. Non-LFS file makes ZERO RPC calls.
	nonLFS := model.FileDiff{
		Path:     "large.go",
		Raw:      strings.Repeat("raw diff data\n", 10000),
		OldLines: []string{strings.Repeat("x", 50000)},
		NewLines: []string{strings.Repeat("y", 50000)},
		Hunks: []model.DiffHunk{{
			OldStart: 1, NewStart: 1,
			Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: "package main"}},
		}},
	}
	beforeWrite := env.wire.writeBytes.Load()
	if got := env.remoteSvc.LFS.CheckDiffPresence(ctx, env.repo, nonLFS); got != lfs.PresenceUnknown {
		t.Fatalf("non-LFS CheckDiffPresence = %v, want PresenceUnknown", got)
	}
	if delta := env.wire.writeBytes.Load() - beforeWrite; delta != 0 {
		t.Fatalf("non-LFS CheckDiffPresence wrote %d bytes on wire, want 0", delta)
	}

	// 2. Bloated LFS pointer diff strips all non-pointer payload (< 1 KB upload) and returns exact Presence.
	const oid = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ptrText := "version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 2048\n"
	writeFile(t, env.repo, "assets/ptr.bin", ptrText)
	writeFile(t, env.repo, "assets/full.bin", "actual downloaded binary payload")

	bloatedPtrDiff := func(path string) model.FileDiff {
		ctxStr := "index-context"
		return model.FileDiff{
			Path:     path,
			Raw:      strings.Repeat("huge raw diff\n", 10000),
			OldLines: []string{strings.Repeat("a", 80000)},
			NewLines: []string{strings.Repeat("b", 80000)},
			OldTokens: [][]model.HighlightToken{{
				{Text: "tok", Type: "kw", ColorHex: "#ff0000"},
			}},
			Hunks: []model.DiffHunk{{
				OldStart: 1, NewStart: 1,
				Header: "@@ -0,0 +1,3 @@",
				Lines: []model.DiffLine{
					{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1", IndexContext: &ctxStr, Tokens: []model.HighlightToken{{Text: "version", Type: "kw"}}},
					{Kind: model.DiffAddition, Text: "oid sha256:" + oid, Tokens: []model.HighlightToken{{Text: "oid", Type: "kw"}}},
					{Kind: model.DiffAddition, Text: "size 2048", Tokens: []model.HighlightToken{{Text: "size", Type: "kw"}}},
				},
			}},
		}
	}

	beforeWrite = env.wire.writeBytes.Load()
	if got := env.remoteSvc.LFS.CheckDiffPresence(ctx, env.repo, bloatedPtrDiff("assets/ptr.bin")); got != lfs.PresencePointer {
		t.Fatalf("CheckDiffPresence(ptr) = %v, want PresencePointer", got)
	}
	wrotePtr := env.wire.writeBytes.Load() - beforeWrite
	if wrotePtr == 0 || wrotePtr >= 1024 {
		t.Fatalf("LFS pointer CheckDiffPresence wrote %d bytes, want (0, 1024)", wrotePtr)
	}

	beforeWrite = env.wire.writeBytes.Load()
	if got := env.remoteSvc.LFS.CheckDiffPresence(ctx, env.repo, bloatedPtrDiff("assets/full.bin")); got != lfs.PresenceDownloaded {
		t.Fatalf("CheckDiffPresence(full) = %v, want PresenceDownloaded", got)
	}
	wroteFull := env.wire.writeBytes.Load() - beforeWrite
	if wroteFull == 0 || wroteFull >= 1024 {
		t.Fatalf("LFS full CheckDiffPresence wrote %d bytes, want (0, 1024)", wroteFull)
	}

	// 3. One-sided LFS pointer diffs with 500 KB HTML (lots of <>&" that JSON-escape past 1 MiB)
	// in BOTH directions (pointer -> HTML and HTML -> pointer), plus context-line pointer diffs.
	htmlChunk := `<div data-k="v">&amp;<span>hello</span></div>`
	htmlLines := make([]model.DiffLine, 0, 12000)
	for range 12000 {
		htmlLines = append(htmlLines, model.DiffLine{Kind: model.DiffAddition, Text: htmlChunk})
	}
	htmlDelLines := make([]model.DiffLine, len(htmlLines))
	for i, ln := range htmlLines {
		ln.Kind = model.DiffDeletion
		htmlDelLines[i] = ln
	}
	ptrDelLines := []model.DiffLine{
		{Kind: model.DiffDeletion, Text: "version https://git-lfs.github.com/spec/v1"},
		{Kind: model.DiffDeletion, Text: "oid sha256:" + oid},
		{Kind: model.DiffDeletion, Text: "size 2048"},
	}
	ptrAddLines := []model.DiffLine{
		{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1"},
		{Kind: model.DiffAddition, Text: "oid sha256:" + oid},
		{Kind: model.DiffAddition, Text: "size 2048"},
	}
	ctxPtrLines := []model.DiffLine{
		{Kind: model.DiffContext, Text: "version https://git-lfs.github.com/spec/v1"},
		{Kind: model.DiffContext, Text: "oid sha256:" + oid},
		{Kind: model.DiffDeletion, Text: "size 1024"},
		{Kind: model.DiffAddition, Text: "size 2048"},
	}

	for _, tc := range []struct {
		name  string
		hunks []model.DiffHunk
	}{
		{
			name: "pointer_to_500KB_html",
			hunks: []model.DiffHunk{{
				OldStart: 1, OldCount: 3, NewStart: 1, NewCount: len(htmlLines),
				Lines: append(slices.Clone(ptrDelLines), htmlLines...),
			}},
		},
		{
			name: "500KB_html_to_pointer",
			hunks: []model.DiffHunk{{
				OldStart: 1, OldCount: len(htmlDelLines), NewStart: 1, NewCount: 3,
				Lines: append(slices.Clone(htmlDelLines), ptrAddLines...),
			}},
		},
		{
			name: "context_line_pointer",
			hunks: []model.DiffHunk{{
				OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
				Lines: ctxPtrLines,
			}},
		},
	} {
		for _, targetFile := range []struct {
			path string
			want lfs.Presence
		}{
			{"assets/ptr.bin", lfs.PresencePointer},
			{"assets/full.bin", lfs.PresenceDownloaded},
		} {
			d := model.FileDiff{Path: targetFile.path, Hunks: tc.hunks}
			before := env.wire.writeBytes.Load()
			got := env.remoteSvc.LFS.CheckDiffPresence(ctx, env.repo, d)
			wrote := env.wire.writeBytes.Load() - before
			if got != targetFile.want {
				t.Fatalf("%s (%s): presence = %v, want %v", tc.name, targetFile.path, got, targetFile.want)
			}
			if wrote == 0 || wrote >= 1024 {
				t.Fatalf("%s (%s): wrote %d bytes, want (0, 1024)", tc.name, targetFile.path, wrote)
			}
		}
	}
}

func TestSlimHighlightParityEOFNewlineEmptyCRLFAndRename(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	// Seed initial files for Markdown, empty-file transition, CRLF, and no-trailing-LF.
	writeFile(t, env.repo, "doc.md", "plain text\n")
	writeFile(t, env.repo, "emptied.go", "package p\n")
	writeFile(t, env.repo, "crlf.md", "old line\r\n")
	writeFile(t, env.repo, "nolf.md", "before")
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"doc.md", "emptied.go", "crlf.md", "nolf.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "seed highlight parity fixtures"}); err != nil {
		t.Fatal(err)
	}

	// Modify files to cover every EOF/empty edge case.
	writeFile(t, env.repo, "doc.md", "# heading\n")
	writeFile(t, env.repo, "emptied.go", "")
	writeFile(t, env.repo, "crlf.md", "# heading\r\nbody\r\n")
	writeFile(t, env.repo, "nolf.md", "# heading")

	checkParity := func(name, path string, staged bool) model.FileDiff {
		t.Helper()
		opts := diff.DiffOptions{Highlight: true, Staged: staged}
		want, err := env.localSvc.Diff.GetFileDiff(ctx, env.repo, path, opts)
		if err != nil {
			t.Fatalf("%s local: %v", name, err)
		}
		got, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, path, opts)
		if err != nil {
			t.Fatalf("%s remote: %v", name, err)
		}
		if !reflect.DeepEqual(got.OldTokens, want.OldTokens) {
			t.Fatalf("%s OldTokens mismatch:\ngot  %+v\nwant %+v", name, got.OldTokens, want.OldTokens)
		}
		if !reflect.DeepEqual(got.NewTokens, want.NewTokens) {
			t.Fatalf("%s NewTokens mismatch:\ngot  %+v\nwant %+v", name, got.NewTokens, want.NewTokens)
		}
		return got
	}

	// 1. Markdown "# heading\n" must produce heading token Type & Text matching server exactly.
	md := checkParity("markdown_trailing_lf", "doc.md", false)
	if len(md.NewTokens) != 2 || len(md.NewTokens[0]) == 0 {
		t.Fatalf("markdown expected 2 token rows with tokens on row 0, got %+v", md.NewTokens)
	}
	if !slices.ContainsFunc(md.NewTokens[0], func(tok model.HighlightToken) bool {
		return strings.Contains(tok.Type, "Heading") && strings.Contains(tok.Text, "heading")
	}) {
		t.Fatalf("markdown row 0 missing heading token: %+v", md.NewTokens[0])
	}

	// 2. Empty file "" must produce 1 token row matching server.
	emptied := checkParity("empty_new_file", "emptied.go", false)
	if len(emptied.NewTokens) != 1 {
		t.Fatalf("empty file expected 1 token row, got %d (%+v)", len(emptied.NewTokens), emptied.NewTokens)
	}

	// 3. CRLF file.
	checkParity("crlf_markdown", "crlf.md", false)

	// 4. File without trailing LF.
	nolf := checkParity("no_trailing_lf", "nolf.md", false)
	if len(nolf.NewTokens) != 1 {
		t.Fatalf("no-trailing-LF file expected 1 token row, got %d", len(nolf.NewTokens))
	}

	// 5. Renamed file with different extension so OldPath (".txt") differs from Path (".go").
	baseRename := "package p\n\nfunc alpha() int { return 1 }\nfunc beta() int { return 2 }\nfunc gamma() int { return 3 }\nfunc hello() int { return 42 }\n"
	writeFile(t, env.repo, "rename_src.txt", baseRename)
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"rename_src.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "add rename_src.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(env.repo, "rename_src.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.repo, "rename_dst.go", strings.Replace(baseRename, "42", "43", 1))
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"rename_src.txt", "rename_dst.go"}); err != nil {
		t.Fatal(err)
	}
	renamed := checkParity("renamed_ext", "rename_dst.go", true)
	if renamed.OldPath != "rename_src.txt" {
		t.Fatalf("expected OldPath=rename_src.txt, got %q", renamed.OldPath)
	}
}

func TestSlimWireLegacyServer(t *testing.T) {
	want := model.FileDiff{
		Path: "src/demo.go",
		Hunks: []model.DiffHunk{{
			Header: "@@ -1 +1 @@",
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, Text: "old"},
				{Kind: model.DiffAddition, Text: "new"},
			},
		}},
		OldTokens: [][]model.HighlightToken{{{Text: "old"}}},
		NewTokens: [][]model.HighlightToken{{{Text: "new"}}},
	}
	cClient, cServer := net.Pipe()
	peer := rpc.NewConn(cServer)
	defer peer.Close()
	peer.Handle(rpc.MethodSessionHello, func(_ context.Context, req *rpc.Request) (any, error) {
		var hello rpc.HelloRequest
		if err := json.Unmarshal(req.Params, &hello); err != nil {
			return nil, err
		}
		caps := hello.Capabilities
		if !slices.Contains(caps, "deflate") || !slices.Contains(caps, "slim_wire_v2") || slices.Contains(caps, "slim_wire") {
			t.Errorf("unexpected client capabilities: %v", caps)
		}
		peer.SetDeflate(slices.Contains(caps, "deflate"))
		return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion, Capabilities: []string{"deflate", "slim_wire"}}, nil
	})
	peer.Handle(server.MethodDiffGetFileDiff, func(context.Context, *rpc.Request) (any, error) {
		return want, nil
	})
	sess, svc, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if !sess.Conn().DeflateEnabled() || !peer.DeflateEnabled() || slices.Contains(sess.Hello().Capabilities, rpc.CapabilitySlimWire) {
		t.Fatalf("expected deflate without slim_wire_v2, got %v", sess.Hello().Capabilities)
	}
	got, err := svc.Diff.GetFileDiff(t.Context(), "/repo", want.Path, diff.DiffOptions{Highlight: true})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy GetFileDiff = %+v, %v, want %+v", got, err, want)
	}
}

func TestSlimPreviewDecodeErrorAndMissingOmittedData(t *testing.T) {
	runCase := func(t *testing.T, emitMalformed bool, resp any) error {
		t.Helper()
		cClient, cServer := net.Pipe()
		defer cClient.Close()
		defer cServer.Close()

		mux := rpc.NewMux()
		mux.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
			return rpc.HelloResponse{
				ProtocolVersion: rpc.ProtocolVersion,
				Capabilities:    []string{rpc.CapabilitySlimWire},
			}, nil
		})
		mux.Handle(server.MethodDiffGetFileDiff, func(_ context.Context, req *rpc.Request) (any, error) {
			if emitMalformed {
				// Emit a valid JSON string as preview payload that fails decoding into model.FileDiff.
				_ = req.EmitStream(server.StreamDiffPreview, "not-a-file-diff-object")
			}
			return resp, nil
		})
		srvConn := rpc.NewConn(cServer, rpc.WithMux(mux))
		defer srvConn.Close()

		sess, svc, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{})
		if err != nil {
			t.Fatalf("NewServices: %v", err)
		}
		defer sess.Close()

		_, err = svc.Diff.GetFileDiff(t.Context(), "/repo", "pic.png", diff.DiffOptions{
			PublishPreview: func(model.FileDiff) {},
		})
		return err
	}

	for name, resp := range map[string]any{
		"bare FileDiff": model.FileDiff{Path: "pic.png"},
		"null diff":     json.RawMessage(`{"diff":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			err := runCase(t, false, resp)
			if err == nil || !strings.Contains(err.Error(), "missing diff payload") || !strings.Contains(err.Error(), server.MethodDiffGetFileDiff) {
				t.Fatalf("expected missing diff error for GetFileDiff, got %v", err)
			}
		})
	}

	// Malformed preview frame + OmitImageOld: must return error instead of empty image data.
	err := runCase(t, true, server.SlimFileDiff{
		OmitImageOld: true,
		Diff: &model.FileDiff{
			Kind:  model.DiffKindImage,
			Path:  "pic.png",
			Image: &model.ImageDiff{Old: &model.ImageSide{Format: "png"}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "missing preview image old") {
		t.Fatalf("expected missing preview image old error, got %v", err)
	}

	// Missing preview frame + OmitImageNew: must return error.
	err = runCase(t, false, server.SlimFileDiff{
		OmitImageNew: true,
		Diff: &model.FileDiff{
			Kind:  model.DiffKindImage,
			Path:  "pic.png",
			Image: &model.ImageDiff{New: &model.ImageSide{Format: "png"}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "missing preview image new") {
		t.Fatalf("expected missing preview image new error, got %v", err)
	}

	// Malformed preview frame + OmitTable: must return error instead of nil table.
	err = runCase(t, true, server.SlimFileDiff{
		OmitTable: true,
		Diff: &model.FileDiff{
			Kind: model.DiffKindTable,
			Path: "sheet.csv",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "missing preview table") {
		t.Fatalf("expected missing preview table error, got %v", err)
	}
}

func TestSlimStageAndDiscardHunkStripTokens(t *testing.T) {
	// 1. Wire spy verifies StageHunk and DiscardHunk strip Tokens before sending while preserving IndexContext and caller slice.
	cClient, cServer := net.Pipe()
	defer cClient.Close()
	defer cServer.Close()

	var stageReq server.StageHunkReq
	var discardReq server.DiscardHunkReq
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
		return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion, Capabilities: []string{rpc.CapabilityDeflate, rpc.CapabilitySlimWire}}, nil
	})
	mux.Handle(server.MethodDiffStageHunk, func(_ context.Context, req *rpc.Request) (any, error) {
		if err := json.Unmarshal(req.Params, &stageReq); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	})
	mux.Handle(server.MethodDiffDiscardHunk, func(_ context.Context, req *rpc.Request) (any, error) {
		if err := json.Unmarshal(req.Params, &discardReq); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	})
	srvConn := rpc.NewConn(cServer, rpc.WithMux(mux))
	defer srvConn.Close()

	sess, spySvc, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	idxCtx := "exact-preimage"
	hunk := model.DiffHunk{
		OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
		Header: "@@ -1 +1 @@",
		Lines: []model.DiffLine{
			{Kind: model.DiffDeletion, Text: "old", OldLine: 1, Tokens: []model.HighlightToken{{Text: "old", Type: "kw"}}, IndexContext: &idxCtx},
			{Kind: model.DiffAddition, Text: "new", NewLine: 1, Tokens: []model.HighlightToken{{Text: "new", Type: "kw"}}},
		},
	}
	if err := spySvc.Diff.StageHunk(t.Context(), "/repo", "a.go", hunk, false); err != nil {
		t.Fatalf("spy StageHunk: %v", err)
	}
	if err := spySvc.Diff.DiscardHunk(t.Context(), "/repo", "a.go", hunk); err != nil {
		t.Fatalf("spy DiscardHunk: %v", err)
	}
	for _, got := range []model.DiffHunk{stageReq.Hunk, discardReq.Hunk} {
		if len(got.Lines) != 2 {
			t.Fatalf("unexpected lines sent: %+v", got.Lines)
		}
		for i, ln := range got.Lines {
			if len(ln.Tokens) != 0 {
				t.Fatalf("line %d still carried Tokens on wire: %+v", i, ln.Tokens)
			}
		}
		if got.Lines[0].IndexContext == nil || *got.Lines[0].IndexContext != idxCtx {
			t.Fatalf("IndexContext not preserved: %+v", got.Lines[0].IndexContext)
		}
	}
	// Caller's hunk slice must not have been mutated.
	if len(hunk.Lines[0].Tokens) != 1 {
		t.Fatal("stripHunkTokens mutated caller's hunk slice")
	}

	// 2. End-to-end StageHunk (stage + unstage) and DiscardHunk against a real repo succeed.
	env := newSlimEnv(t)
	ctx := t.Context()
	writeFile(t, env.repo, "base.txt", "line1\nline2-changed\n")
	d, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "base.txt", diff.DiffOptions{Highlight: true})
	if err != nil || len(d.Hunks) == 0 {
		t.Fatalf("GetFileDiff base.txt: hunks=%d err=%v", len(d.Hunks), err)
	}
	if err := env.remoteSvc.Diff.StageHunk(ctx, env.repo, "base.txt", d.Hunks[0], false); err != nil {
		t.Fatalf("e2e StageHunk: %v", err)
	}
	stagedDiff, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "base.txt", diff.DiffOptions{Staged: true, Highlight: true})
	if err != nil || len(stagedDiff.Hunks) == 0 {
		t.Fatalf("expected staged hunk after StageHunk: hunks=%d err=%v", len(stagedDiff.Hunks), err)
	}
	if err := env.remoteSvc.Diff.StageHunk(ctx, env.repo, "base.txt", stagedDiff.Hunks[0], true); err != nil {
		t.Fatalf("e2e UnstageHunk: %v", err)
	}
	if err := env.remoteSvc.Diff.DiscardHunk(ctx, env.repo, "base.txt", d.Hunks[0]); err != nil {
		t.Fatalf("e2e DiscardHunk: %v", err)
	}
	afterDiscard, err := os.ReadFile(filepath.Join(env.repo, "base.txt"))
	if err != nil || string(afterDiscard) != "line1\nline2\n" {
		t.Fatalf("base.txt after DiscardHunk = %q err=%v", string(afterDiscard), err)
	}
}

func TestSlimWireDiffOptionsOverRPC(t *testing.T) {
	env := newSlimEnv(t)
	ctx := t.Context()

	// Seed CSV (40 rows) and large PNG (256x128).
	var oldCSV, newCSV strings.Builder
	oldCSV.WriteString("id,name,score\n")
	newCSV.WriteString("id,name,score\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&oldCSV, "r%02d,item%d,%d\n", i, i, i*10)
		score := i * 10
		if i == 5 || i == 25 {
			score = 999
		}
		fmt.Fprintf(&newCSV, "r%02d,item%d,%d\n", i, i, score)
	}
	bigPNG1 := makeNoisyPNG(t, 256, 128, 0x9e3779b9)
	bigPNG2 := makeNoisyPNG(t, 256, 128, 0x12345678)

	writeFile(t, env.repo, "rows.csv", oldCSV.String())
	writeBytes(t, env.repo, "big.png", bigPNG1)
	if err := env.remoteSvc.Diff.StageFiles(ctx, env.repo, []string{"rows.csv", "big.png"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.remoteSvc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "seed compact fixtures"}); err != nil {
		t.Fatal(err)
	}

	writeFile(t, env.repo, "rows.csv", newCSV.String())
	writeBytes(t, env.repo, "big.png", bigPNG2)
	writeFile(t, env.repo, "base.txt", "line1\nline2-edited\n")

	// 1. ChangedOnly over RPC.
	compactCSV, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "rows.csv", diff.DiffOptions{
		TableDiffOptions: diff.TableDiffOptions{ChangedOnly: true},
	})
	if err != nil {
		t.Fatalf("ChangedOnly GetFileDiff: %v", err)
	}
	if compactCSV.Table == nil || len(compactCSV.Table.Sheets) != 1 || len(compactCSV.Table.Sheets[0].Rows) != 2 {
		t.Fatalf("ChangedOnly rows = %+v, want 2 changed rows", compactCSV.Table)
	}

	// 2. OmitFullDocument over RPC.
	compactText, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "base.txt", diff.DiffOptions{
		Highlight:        true,
		OmitFullDocument: true,
	})
	if err != nil {
		t.Fatalf("OmitFullDocument GetFileDiff: %v", err)
	}
	if compactText.Raw != "" || compactText.OldLines != nil || compactText.NewLines != nil || compactText.OldTokens != nil || compactText.NewTokens != nil {
		t.Fatalf("OmitFullDocument leaked full doc fields: raw=%d old=%d new=%d oldTok=%d newTok=%d",
			len(compactText.Raw), len(compactText.OldLines), len(compactText.NewLines), len(compactText.OldTokens), len(compactText.NewTokens))
	}
	if len(compactText.Hunks) == 0 {
		t.Fatal("OmitFullDocument should still return Hunks")
	}

	// 3. MaxImageDim over RPC.
	compactImg, err := env.remoteSvc.Diff.GetFileDiff(ctx, env.repo, "big.png", diff.DiffOptions{
		MaxImageDim: 64,
	})
	if err != nil {
		t.Fatalf("MaxImageDim GetFileDiff: %v", err)
	}
	if compactImg.Image == nil || compactImg.Image.New == nil || len(compactImg.Image.New.Data) == 0 {
		t.Fatalf("expected downscaled image data, got %+v", compactImg.Image)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(compactImg.Image.New.Data))
	if err != nil {
		t.Fatalf("decode downscaled image: %v", err)
	}
	if cfg.Width > 64 || cfg.Height > 64 {
		t.Fatalf("downscaled image dimensions = %dx%d, want <= 64", cfg.Width, cfg.Height)
	}
}

func TestSlimHeartbeatSurvivalWithInboundTrickle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cClient, cServer := net.Pipe()
		defer cClient.Close()
		defer cServer.Close()

		// Behavior per ping (1-indexed):
		//   1, 2: ignore ping, trickle inbound event during timeout window -> graceSkips 1, 2 (survives)
		//   3:    answer ping -> resets graceSkips to 0 (survives)
		//   4, 5, 6: ignore ping, trickle inbound event -> graceSkips 1, 2, 3 (survives)
		//   7:    ignore ping, trickle inbound event -> exceeds cap of 3 -> disconnects!
		var pingCount atomic.Int32
		var writeMu sync.Mutex
		writePeer := func(f rpc.Frame) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = rpc.WriteFrame(cServer, f)
		}

		go func() {
			for {
				f, err := rpc.ReadFrame(cServer)
				if err != nil {
					return
				}
				if f.Type != rpc.FrameRequest {
					continue
				}
				switch f.Method {
				case rpc.MethodSessionHello:
					res, _ := json.Marshal(rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion})
					writePeer(rpc.Frame{Type: rpc.FrameResponse, ID: f.ID, Result: res})
				case rpc.MethodSessionPing:
					n := pingCount.Add(1)
					if n == 3 {
						writePeer(rpc.Frame{Type: rpc.FrameResponse, ID: f.ID, Result: json.RawMessage(`{}`)})
						continue
					}
					// Simulate slow inbound data arriving while the ping is waiting.
					go func() {
						time.Sleep(20 * time.Millisecond)
						writePeer(rpc.Frame{Type: rpc.FrameEvent, Topic: "keepalive-trickle", Payload: json.RawMessage(`{}`)})
					}()
				}
			}
		}()

		disconnected := make(chan error, 1)
		sess, _, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{
			HeartbeatInterval: 100 * time.Millisecond,
			HeartbeatTimeout:  50 * time.Millisecond,
			OnDisconnect: func(err error) {
				disconnected <- err
			},
		})
		if err != nil {
			t.Fatalf("NewServices: %v", err)
		}

		// Wait until ping 6 has timed out (6 pings * 100ms + 50ms = 650ms, well before ping 7 at 700ms).
		time.Sleep(680 * time.Millisecond)
		synctest.Wait()
		select {
		case err := <-disconnected:
			t.Fatalf("session disconnected prematurely at pingCount=%d: %v", pingCount.Load(), err)
		default:
		}
		if got := pingCount.Load(); got < 6 {
			t.Fatalf("expected >= 6 pings during survival window, got %d", got)
		}

		// Advance past ping 7 timeout (4th consecutive timeout since ping 3 reset -> must disconnect).
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		select {
		case err := <-disconnected:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("disconnect err = %v, want context.DeadlineExceeded", err)
			}
		default:
			t.Fatalf("expected disconnect after exceeding grace cap (pingCount=%d)", pingCount.Load())
		}
		<-sess.Done()
	})

	// Silent peer (no inbound traffic during ping timeout) disconnects immediately on the first timeout.
	synctest.Test(t, func(t *testing.T) {
		cClient, cServer := net.Pipe()
		defer cClient.Close()
		defer cServer.Close()

		var pingCount atomic.Int32
		go func() {
			for {
				f, err := rpc.ReadFrame(cServer)
				if err != nil {
					return
				}
				if f.Type == rpc.FrameRequest && f.Method == rpc.MethodSessionHello {
					res, _ := json.Marshal(rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion})
					_ = rpc.WriteFrame(cServer, rpc.Frame{Type: rpc.FrameResponse, ID: f.ID, Result: res})
				} else if f.Type == rpc.FrameRequest && f.Method == rpc.MethodSessionPing {
					pingCount.Add(1)
				}
			}
		}()

		disconnected := make(chan error, 1)
		sess, _, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{
			HeartbeatInterval: 100 * time.Millisecond,
			HeartbeatTimeout:  50 * time.Millisecond,
			OnDisconnect: func(err error) {
				disconnected <- err
			},
		})
		if err != nil {
			t.Fatalf("NewServices: %v", err)
		}

		time.Sleep(160 * time.Millisecond)
		synctest.Wait()
		select {
		case err := <-disconnected:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("silent peer disconnect err = %v, want context.DeadlineExceeded", err)
			}
		default:
			t.Fatal("silent peer did not disconnect on first ping timeout")
		}
		if got := pingCount.Load(); got != 1 {
			t.Fatalf("silent peer pingCount = %d, want 1", got)
		}
		<-sess.Done()
	})
}
