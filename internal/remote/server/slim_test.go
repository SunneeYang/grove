package server_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

const frameFlagCompressed uint32 = 1 << 31
const frameLengthMask uint32 = ^frameFlagCompressed

type spyConn struct {
	net.Conn
	mu          sync.Mutex
	serverBytes bytes.Buffer
}

func (c *spyConn) Write(p []byte) (int, error) {
	// Record before writing so synchronous net.Pipe readers cannot unblock and
	// inspect serverHeaders() before the written bytes are appended.
	c.mu.Lock()
	start := c.serverBytes.Len()
	c.serverBytes.Write(p)
	c.mu.Unlock()
	n, err := c.Conn.Write(p)
	if n < len(p) {
		c.mu.Lock()
		c.serverBytes.Truncate(start + n)
		c.mu.Unlock()
	}
	return n, err
}

func (c *spyConn) serverHeaders() []uint32 {
	c.mu.Lock()
	data := append([]byte(nil), c.serverBytes.Bytes()...)
	c.mu.Unlock()

	var hdrs []uint32
	for len(data) >= 4 {
		h := binary.BigEndian.Uint32(data[:4])
		n := int(h & frameLengthMask)
		if len(data) < 4+n {
			break
		}
		hdrs = append(hdrs, h)
		data = data[4+n:]
	}
	return hdrs
}

func encodeTestPNG(t *testing.T, w, h int, fill color.RGBA, accent color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if x < w/2 {
				img.SetRGBA(x, y, fill)
			} else {
				img.SetRGBA(x, y, accent)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func writeTestBytes(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWireDiffOptionsRoundTrip(t *testing.T) {
	in := diff.DiffOptions{
		TableDiffOptions: diff.TableDiffOptions{
			Format:      "csv",
			Keys:        []string{"id"},
			AlignByRow:  true,
			ChangedOnly: true,
		},
		PublishPreview:   func(model.FileDiff) {},
		Staged:           true,
		Force:            true,
		ContextLines:     5,
		Highlight:        true,
		IgnoreWhitespace: true,
		SkipPixelDiff:    true,
		OmitFullDocument: true,
		MaxImageDim:      1280,
		KnownStatus:      "M",
		KnownOldPath:     "old.csv",
	}

	wire := server.FromDiffOptions(in)
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal WireDiffOptions: %v", err)
	}
	var decoded server.WireDiffOptions
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal WireDiffOptions: %v", err)
	}
	got := decoded.ToDiffOptions(nil)
	if !got.ChangedOnly || !got.OmitFullDocument || got.MaxImageDim != 1280 {
		t.Fatalf("compact fields lost in round-trip: %+v", got)
	}
	if !decoded.StreamPreview || got.Format != "csv" || !got.AlignByRow || got.ContextLines != 5 || !got.Highlight || !got.SkipPixelDiff {
		t.Fatalf("base fields lost in round-trip: wire=%+v got=%+v", decoded, got)
	}
}

func TestSlimWireServerNegotiationAndStripping(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "slim-repo")
	seedGitRepo(t, repo)

	// Add initial Go, CSV, and PNG files and commit them.
	goV1 := "package demo\n\n" + strings.Repeat("var value = 1\n", 120)
	goV2 := "package demo\n\n" + strings.Repeat("var value = 2\n", 120)
	csvV1 := "id,name,val\n1,alpha,10\n2,beta,20\n3,gamma,30\n"
	csvV2 := "id,name,val\n1,alpha,10\n2,beta,99\n3,gamma,30\n"
	pngV1 := encodeTestPNG(t, 48, 48, color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255})
	pngV2 := encodeTestPNG(t, 48, 48, color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255})

	writeTestFile(t, repo, "sample.go", goV1)
	writeTestFile(t, repo, "data.csv", csvV1)
	writeTestBytes(t, repo, "pic.png", pngV1)

	cfg := config.Default()
	cfg.Roots = []string{root}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()

	if err := svc.Diff.StageFiles(t.Context(), repo, []string{"sample.go", "data.csv", "pic.png"}); err != nil {
		t.Fatal(err)
	}
	baseCommit, err := svc.Diff.Commit(t.Context(), repo, diff.CommitOptions{Message: "add fixtures"})
	if err != nil {
		t.Fatal(err)
	}

	// Second commit modifying sample.go for commit/range diff checks.
	writeTestFile(t, repo, "sample.go", goV2)
	if err := svc.Diff.StageFiles(t.Context(), repo, []string{"sample.go"}); err != nil {
		t.Fatal(err)
	}
	headCommit, err := svc.Diff.Commit(t.Context(), repo, diff.CommitOptions{Message: "update sample.go"})
	if err != nil {
		t.Fatal(err)
	}

	// Create a stash modifying sample.go.
	writeTestFile(t, repo, "sample.go", strings.Replace(goV2, "var value = 2", "var value = 3", 1))
	if _, err := svc.Stash.Save(t.Context(), repo, stash.SaveOptions{Message: "stash sample"}); err != nil {
		t.Fatal(err)
	}

	// Leave unstaged modifications for sample.go, data.csv, pic.png.
	writeTestFile(t, repo, "sample.go", strings.Replace(goV2, "var value = 2", "var value = 4", 1))
	writeTestFile(t, repo, "data.csv", csvV2)
	writeTestBytes(t, repo, "pic.png", pngV2)

	h, err := server.NewHandler(server.Config{AppConfig: cfg, Services: svc, LockedRoots: true})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	dial := func(t *testing.T, caps []string) (*rpc.Conn, *spyConn, rpc.HelloResponse) {
		t.Helper()
		cClient, cServer := net.Pipe()
		spy := &spyConn{Conn: cServer}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = h.ServeConn(t.Context(), spy)
		}()
		conn := rpc.NewConn(cClient)
		t.Cleanup(func() {
			_ = conn.Close()
			<-done
		})
		var hello rpc.HelloResponse
		if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
			ProtocolVersion: rpc.ProtocolVersion,
			Capabilities:    caps,
		}, &hello); err != nil {
			t.Fatalf("Hello(%v): %v", caps, err)
		}
		if slices.Contains(hello.Capabilities, rpc.CapabilityDeflate) {
			conn.SetDeflate(true)
		}
		return conn, spy, hello
	}

	// 1. Slim + deflate session: verify stripping across all 5 diff RPCs, preview dedup, and history graph.
	slimConn, slimSpy, slimHello := dial(t, []string{rpc.CapabilityDeflate, rpc.CapabilitySlimWire})
	if !slices.Contains(slimHello.Capabilities, rpc.CapabilityDeflate) || !slices.Contains(slimHello.Capabilities, rpc.CapabilitySlimWire) {
		t.Fatalf("expected deflate + slim_wire_v2 in capabilities, got %v", slimHello.Capabilities)
	}

	checkStrippedTokens := func(name string, method string, params any) {
		t.Helper()
		var env server.SlimFileDiff
		if err := slimConn.Call(t.Context(), method, params, &env); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := env.Diff
		if out == nil {
			t.Fatalf("%s: missing diff payload", name)
		}
		if len(out.OldLines) == 0 || len(out.NewLines) == 0 {
			t.Fatalf("%s: expected OldLines/NewLines present, got %d/%d", name, len(out.OldLines), len(out.NewLines))
		}
		if len(out.OldTokens) != 0 || len(out.NewTokens) != 0 {
			t.Fatalf("%s: expected OldTokens/NewTokens stripped on slim wire, got %d/%d", name, len(out.OldTokens), len(out.NewTokens))
		}
		if env.OldTokenRows == 0 || env.NewTokenRows == 0 {
			t.Fatalf("%s: expected OldTokenRows/NewTokenRows > 0, got %d/%d", name, env.OldTokenRows, env.NewTokenRows)
		}
	}

	hlOpts := server.FromDiffOptions(diff.DiffOptions{Highlight: true})
	checkStrippedTokens("Diff.GetFileDiff", server.MethodDiffGetFileDiff, server.GetFileDiffReq{RepoPath: repo, FilePath: "sample.go", Opts: hlOpts})
	checkStrippedTokens("Diff.GetCommitFileDiff", server.MethodDiffGetCommitFileDiff, server.CommitFileDiffReq{RepoPath: repo, CommitHash: headCommit, FilePath: "sample.go", Opts: hlOpts})
	checkStrippedTokens("Diff.GetRangeFileDiff", server.MethodDiffGetRangeFileDiff, server.RangeFileDiffReq{RepoPath: repo, FromRef: baseCommit, ToRef: headCommit, FilePath: "sample.go", Opts: hlOpts})
	checkStrippedTokens("History.GetCommitFileDiff", server.MethodHistoryGetCommitFileDiff, server.CommitFileDiffReq{RepoPath: repo, CommitHash: headCommit, FilePath: "sample.go", Opts: hlOpts})
	checkStrippedTokens("Stash.GetFileDiff", server.MethodStashGetFileDiff, server.StashFileDiffReq{RepoPath: repo, StashRef: "stash@{0}", FilePath: "sample.go", Opts: hlOpts})

	// Image preview dedup on raw wire.
	var imgPreview model.FileDiff
	var imgFinalEnv server.SlimFileDiff
	if err := slimConn.CallStream(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "pic.png",
		Opts:     server.WireDiffOptions{StreamPreview: true},
	}, &imgFinalEnv, func(kind string, payload json.RawMessage) {
		if kind == server.StreamDiffPreview {
			_ = json.Unmarshal(payload, &imgPreview)
		}
	}); err != nil {
		t.Fatalf("slim image diff: %v", err)
	}
	imgFinal := imgFinalEnv.Diff
	if imgFinal == nil || !imgFinalEnv.OmitImageOld || !imgFinalEnv.OmitImageNew {
		t.Fatalf("expected diff with OmitImageOld && OmitImageNew, got %+v", imgFinalEnv)
	}
	if imgPreview.Image == nil || imgPreview.Image.Old == nil || len(imgPreview.Image.Old.Data) == 0 || imgPreview.Image.New == nil || len(imgPreview.Image.New.Data) == 0 {
		t.Fatalf("expected image preview to carry Old/New data, got %+v", imgPreview.Image)
	}
	if imgFinal.Image == nil || imgFinal.Image.Old == nil || imgFinal.Image.New == nil {
		t.Fatalf("expected final image metadata, got %+v", imgFinal.Image)
	}
	if len(imgFinal.Image.Old.Data) != 0 || len(imgFinal.Image.New.Data) != 0 {
		t.Fatalf("expected final image Old/New Data omitted on slim wire, got %d/%d", len(imgFinal.Image.Old.Data), len(imgFinal.Image.New.Data))
	}
	if imgFinal.Image.Old.Width != 48 || imgFinal.Image.New.Height != 48 || imgFinal.Image.Old.Format != "png" || len(imgFinal.Image.DiffPNG) == 0 {
		t.Fatalf("expected preserved metadata + DiffPNG in final image, got old=%+v new=%+v diffLen=%d", imgFinal.Image.Old, imgFinal.Image.New, len(imgFinal.Image.DiffPNG))
	}

	// CSV table preview dedup on raw wire.
	var csvPreview model.FileDiff
	var csvFinalEnv server.SlimFileDiff
	if err := slimConn.CallStream(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "data.csv",
		Opts:     server.WireDiffOptions{StreamPreview: true, Highlight: true},
	}, &csvFinalEnv, func(kind string, payload json.RawMessage) {
		if kind == server.StreamDiffPreview {
			_ = json.Unmarshal(payload, &csvPreview)
		}
	}); err != nil {
		t.Fatalf("slim csv diff: %v", err)
	}
	csvFinal := csvFinalEnv.Diff
	if csvFinal == nil || !csvFinalEnv.OmitTable {
		t.Fatalf("expected diff with OmitTable=true for identical preview/final table, got %+v", csvFinalEnv)
	}
	if csvPreview.Table == nil || len(csvPreview.Table.Sheets) != 1 {
		t.Fatalf("expected csv preview to carry Table, got %+v", csvPreview.Table)
	}
	if csvFinal.Table != nil {
		t.Fatalf("expected final csv response to omit Table on slim wire, got %+v", csvFinal.Table)
	}
	if len(csvFinal.Hunks) == 0 {
		t.Fatal("expected final csv response to include Hunks")
	}

	// History.ListCommits strips Graph on slim wire.
	var slimCommits []model.CommitItem
	if err := slimConn.Call(t.Context(), server.MethodHistoryListCommits, server.ListCommitsReq{
		RepoPath: repo,
		Query:    history.CommitQuery{Limit: 10},
	}, &slimCommits); err != nil {
		t.Fatalf("slim ListCommits: %v", err)
	}
	if len(slimCommits) < 2 {
		t.Fatalf("expected >= 2 commits, got %d", len(slimCommits))
	}
	for i, c := range slimCommits {
		if c.Graph != nil {
			t.Fatalf("commit %d unexpectedly had Graph on slim wire: %+v", i, c.Graph)
		}
	}

	// Verify server actually compressed frames when deflate was negotiated.
	compressedFrames := 0
	for _, hdr := range slimSpy.serverHeaders() {
		if hdr&frameFlagCompressed != 0 {
			compressedFrames++
		}
	}
	if compressedFrames == 0 {
		t.Fatal("expected server to emit compressed frames after deflate negotiation")
	}

	t.Run("legacy slim_wire with deflate", func(t *testing.T) {
		conn, spy, hello := dial(t, []string{"deflate", "slim_wire"})
		if !conn.DeflateEnabled() || slices.Contains(hello.Capabilities, "slim_wire") || slices.Contains(hello.Capabilities, "slim_wire_v2") {
			t.Fatalf("expected deflate without either slim capability, got %v", hello.Capabilities)
		}
		var got model.FileDiff
		if err := conn.Call(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
			RepoPath: repo, FilePath: "sample.go", Opts: hlOpts,
		}, &got); err != nil {
			t.Fatal(err)
		}
		if got.Path != "sample.go" || len(got.Hunks) == 0 || len(got.OldTokens) == 0 || len(got.NewTokens) == 0 {
			t.Fatalf("incomplete plain diff: path=%q hunks=%d tokens=%d/%d", got.Path, len(got.Hunks), len(got.OldTokens), len(got.NewTokens))
		}
		// Ensure the spy has recorded the full diff before checking its header.
		if err := conn.Call(t.Context(), rpc.MethodSessionPing, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(spy.serverHeaders(), func(h uint32) bool { return h&frameFlagCompressed != 0 }) {
			t.Fatal("expected compressed plain diff")
		}
	})

	// 2. Legacy client without capabilities on the SAME Handler still gets uncompressed full responses
	// and proves server did not mutate shared caches in internal/core/diff.
	legacyConn, legacySpy, legacyHello := dial(t, nil)
	if slices.Contains(legacyHello.Capabilities, rpc.CapabilityDeflate) || slices.Contains(legacyHello.Capabilities, rpc.CapabilitySlimWire) {
		t.Fatalf("legacy client should not receive deflate/slim_wire_v2 caps, got %v", legacyHello.Capabilities)
	}

	var legacyDiff model.FileDiff
	if err := legacyConn.Call(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "sample.go",
		Opts:     hlOpts,
	}, &legacyDiff); err != nil {
		t.Fatalf("legacy GetFileDiff: %v", err)
	}
	if len(legacyDiff.OldTokens) == 0 || len(legacyDiff.NewTokens) == 0 {
		t.Fatalf("legacy client expected server-populated OldTokens/NewTokens, got %d/%d", len(legacyDiff.OldTokens), len(legacyDiff.NewTokens))
	}

	var legacyImg model.FileDiff
	if err := legacyConn.CallStream(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "pic.png",
		Opts:     server.WireDiffOptions{StreamPreview: true},
	}, &legacyImg, func(string, json.RawMessage) {}); err != nil {
		t.Fatalf("legacy image diff: %v", err)
	}
	if legacyImg.Image == nil || legacyImg.Image.Old == nil || len(legacyImg.Image.Old.Data) == 0 || legacyImg.Image.New == nil || len(legacyImg.Image.New.Data) == 0 {
		t.Fatalf("legacy client expected full final image data, got %+v", legacyImg.Image)
	}

	var legacyCommits []model.CommitItem
	if err := legacyConn.Call(t.Context(), server.MethodHistoryListCommits, server.ListCommitsReq{
		RepoPath: repo,
		Query:    history.CommitQuery{Limit: 10},
	}, &legacyCommits); err != nil {
		t.Fatalf("legacy ListCommits: %v", err)
	}
	for i, c := range legacyCommits {
		if c.Graph == nil {
			t.Fatalf("legacy client expected commit %d Graph populated", i)
		}
	}

	for i, hdr := range legacySpy.serverHeaders() {
		if hdr&frameFlagCompressed != 0 {
			t.Fatalf("legacy server frame %d was compressed (hdr=0x%08x)", i, hdr)
		}
	}
}

func TestHelloRenegotiationDisablesDeflateAndSlimWire(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "reneg-repo")
	seedGitRepo(t, repo)

	goV1 := "package demo\n\n" + strings.Repeat("var value = 1\n", 120)
	goV2 := "package demo\n\n" + strings.Repeat("var value = 2\n", 120)
	writeTestFile(t, repo, "sample.go", goV1)

	cfg := config.Default()
	cfg.Roots = []string{root}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()

	if err := svc.Diff.StageFiles(t.Context(), repo, []string{"sample.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Diff.Commit(t.Context(), repo, diff.CommitOptions{Message: "seed"}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, repo, "sample.go", goV2)

	h, err := server.NewHandler(server.Config{AppConfig: cfg, Services: svc, LockedRoots: true})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	cClient, cServer := net.Pipe()
	spy := &spyConn{Conn: cServer}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.ServeConn(t.Context(), spy)
	}()
	conn := rpc.NewConn(cClient)
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})

	// First Hello enables deflate + slim_wire_v2.
	var hello1 rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Capabilities:    []string{rpc.CapabilityDeflate, rpc.CapabilitySlimWire},
	}, &hello1); err != nil {
		t.Fatalf("Hello1: %v", err)
	}
	if !slices.Contains(hello1.Capabilities, rpc.CapabilityDeflate) || !slices.Contains(hello1.Capabilities, rpc.CapabilitySlimWire) {
		t.Fatalf("Hello1 capabilities = %v, want deflate + slim_wire_v2", hello1.Capabilities)
	}
	conn.SetDeflate(true)

	// Confirm deflate + slim_wire_v2 are active.
	var slimEnv server.SlimFileDiff
	if err := conn.Call(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "sample.go",
		Opts:     server.FromDiffOptions(diff.DiffOptions{Highlight: true}),
	}, &slimEnv); err != nil {
		t.Fatalf("slim GetFileDiff: %v", err)
	}
	if slimEnv.Diff == nil || slimEnv.OldTokenRows == 0 || len(slimEnv.Diff.OldTokens) != 0 {
		t.Fatalf("expected slim response before renegotiation, got %+v", slimEnv)
	}

	// Second Hello with empty Capabilities must turn off both deflate and slim_wire_v2.
	headersBefore := len(spy.serverHeaders())
	var hello2 rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
	}, &hello2); err != nil {
		t.Fatalf("Hello2: %v", err)
	}
	conn.SetDeflate(false)
	if slices.Contains(hello2.Capabilities, rpc.CapabilityDeflate) || slices.Contains(hello2.Capabilities, rpc.CapabilitySlimWire) {
		t.Fatalf("Hello2 should not advertise deflate/slim_wire_v2, got %v", hello2.Capabilities)
	}

	// Subsequent GetFileDiff returns plain model.FileDiff with server-populated tokens and uncompressed frames.
	var plainDiff model.FileDiff
	if err := conn.Call(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "sample.go",
		Opts:     server.FromDiffOptions(diff.DiffOptions{Highlight: true}),
	}, &plainDiff); err != nil {
		t.Fatalf("plain GetFileDiff after renegotiation: %v", err)
	}
	if len(plainDiff.OldTokens) == 0 || len(plainDiff.NewTokens) == 0 {
		t.Fatalf("expected server-populated tokens after disabling slim_wire_v2, got %d/%d", len(plainDiff.OldTokens), len(plainDiff.NewTokens))
	}
	for i, hdr := range spy.serverHeaders()[headersBefore:] {
		if hdr&frameFlagCompressed != 0 {
			t.Fatalf("server frame %d after renegotiation was compressed (hdr=0x%08x)", i, hdr)
		}
	}
}

type tableSwapDiffService struct {
	app.DiffService
	previewTable *model.TableDiff
	finalTable   *model.TableDiff
}

func (s *tableSwapDiffService) GetFileDiff(_ context.Context, _, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	if opts.PublishPreview != nil {
		opts.PublishPreview(model.FileDiff{
			Kind:  model.DiffKindTable,
			Path:  filePath,
			Table: s.previewTable,
		})
	}
	return model.FileDiff{
		Kind:  model.DiffKindTable,
		Path:  filePath,
		Table: s.finalTable,
	}, nil
}

func TestSlimPreviewDifferentFinalTableNotDropped(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "table-repo")
	seedGitRepo(t, repo)

	cfg := config.Default()
	cfg.Roots = []string{root}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()

	previewTbl := &model.TableDiff{Sheets: []model.TableSheetDiff{{Name: "partial", Modified: 1}}}
	finalTbl := &model.TableDiff{Sheets: []model.TableSheetDiff{{Name: "complete", Modified: 5}}}
	svc.Diff = &tableSwapDiffService{
		DiffService:  svc.Diff,
		previewTable: previewTbl,
		finalTable:   finalTbl,
	}

	h, err := server.NewHandler(server.Config{AppConfig: cfg, Services: svc, LockedRoots: true})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	cClient, cServer := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.ServeConn(t.Context(), cServer)
	}()
	conn := rpc.NewConn(cClient)
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})

	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Capabilities:    []string{rpc.CapabilitySlimWire},
	}, &hello); err != nil {
		t.Fatalf("Hello: %v", err)
	}

	var gotPreview model.FileDiff
	var gotFinal server.SlimFileDiff
	if err := conn.CallStream(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repo,
		FilePath: "sheet.csv",
		Opts:     server.WireDiffOptions{StreamPreview: true},
	}, &gotFinal, func(kind string, payload json.RawMessage) {
		if kind == server.StreamDiffPreview {
			_ = json.Unmarshal(payload, &gotPreview)
		}
	}); err != nil {
		t.Fatalf("GetFileDiff: %v", err)
	}
	if gotPreview.Table == nil || gotPreview.Table.Sheets[0].Name != "partial" {
		t.Fatalf("expected partial preview table, got %+v", gotPreview.Table)
	}
	if gotFinal.OmitTable {
		t.Fatal("expected OmitTable=false when final table differs from preview pointer")
	}
	if gotFinal.Diff == nil || gotFinal.Diff.Table == nil || len(gotFinal.Diff.Table.Sheets) != 1 || gotFinal.Diff.Table.Sheets[0].Name != "complete" {
		t.Fatalf("expected complete final table preserved, got %+v", gotFinal.Diff)
	}
}
