package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/remote/peer"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

type rpcTestClient struct {
	t      *testing.T
	srv    *serveServer
	stdinW *io.PipeWriter
	stderr bytes.Buffer
	done   chan error

	writeMu sync.Mutex
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan rpcMessage

	notifCh     chan rpcMessage
	serverReqCh chan rpcMessage
}

func startTestServe(t *testing.T, configPath string, configure func(*serveServer)) *rpcTestClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	c := &rpcTestClient{
		t:           t,
		stdinW:      inW,
		done:        make(chan error, 1),
		pending:     make(map[string]chan rpcMessage),
		notifCh:     make(chan rpcMessage, 128),
		serverReqCh: make(chan rpcMessage, 16),
	}

	srv, err := newServeServer(configPath, inR, outW, &c.stderr)
	if err != nil {
		t.Fatalf("newServeServer: %v", err)
	}
	srv.remoteAuthDir = t.TempDir()
	if configure != nil {
		configure(srv)
	}
	c.srv = srv

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		err := srv.serve(ctx)
		_ = outW.Close()
		c.done <- err
	}()

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		br := bufio.NewReader(outR)
		for {
			frame, err := readRPCFrame(br)
			if err != nil {
				return
			}
			var msg rpcMessage
			if err := json.Unmarshal(frame, &msg); err != nil {
				continue
			}
			switch {
			case msg.Method == "" && hasRPCID(msg.ID):
				if key, ok := canonicalRPCID(msg.ID); ok {
					c.pendingMu.Lock()
					ch := c.pending[key]
					delete(c.pending, key)
					c.pendingMu.Unlock()
					if ch != nil {
						ch <- msg
					}
				}
			case msg.Method != "" && hasRPCID(msg.ID):
				c.serverReqCh <- msg
			case msg.Method != "":
				select {
				case c.notifCh <- msg:
				default:
				}
			}
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		<-c.done
		_ = outR.Close()
		<-readerDone
	})

	return c
}

func (c *rpcTestClient) writeRawFrame(payload []byte) {
	c.t.Helper()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if _, err := io.WriteString(c.stdinW, header); err != nil {
		c.t.Fatalf("write frame header: %v", err)
	}
	if _, err := c.stdinW.Write(payload); err != nil {
		c.t.Fatalf("write frame payload: %v", err)
	}
}

func (c *rpcTestClient) sendRequestAsync(id any, method string, params any) (chan rpcMessage, string) {
	c.t.Helper()
	rawID, err := json.Marshal(id)
	if err != nil {
		c.t.Fatal(err)
	}
	key, ok := canonicalRPCID(rawID)
	if !ok {
		c.t.Fatalf("invalid id %v", id)
	}
	ch := make(chan rpcMessage, 1)
	c.pendingMu.Lock()
	c.pending[key] = ch
	c.pendingMu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	c.writeRawFrame(payload)
	return ch, key
}

func (c *rpcTestClient) sendNotification(method string, params any) {
	c.t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	c.writeRawFrame(payload)
}

func (c *rpcTestClient) sendClientResponse(id json.RawMessage, result any, rpcErr *rpcError) {
	c.t.Helper()
	resp := rpcResponseOut{JSONRPC: "2.0", ID: id, Result: result, Error: rpcErr}
	payload, err := json.Marshal(resp)
	if err != nil {
		c.t.Fatal(err)
	}
	c.writeRawFrame(payload)
}

func (c *rpcTestClient) callRaw(method string, params any) rpcMessage {
	c.t.Helper()
	id := c.nextID.Add(1)
	ch, _ := c.sendRequestAsync(id, method, params)
	select {
	case resp := <-ch:
		return resp
	case <-time.After(15 * time.Second):
		c.t.Fatalf("timed out waiting for RPC %s", method)
		return rpcMessage{}
	}
}

func (c *rpcTestClient) call(method string, params any, out any) json.RawMessage {
	c.t.Helper()
	resp := c.callRaw(method, params)
	if resp.Error != nil {
		c.t.Fatalf("RPC %s failed (code=%d): %s", method, resp.Error.Code, resp.Error.Message)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			c.t.Fatalf("decode %s result %s: %v", method, string(resp.Result), err)
		}
	}
	return resp.Result
}

func makePNGBytes(t *testing.T, w, h int, c color.RGBA, changedPixel *image.Point, changedColor color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	if changedPixel != nil {
		img.SetRGBA(changedPixel.X, changedPixel.Y, changedColor)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseArgsServe(t *testing.T) {
	opts, err := parseArgs([]string{"serve", "--stdio"})
	if err != nil || opts.command != "serve" || !opts.stdio {
		t.Fatalf("parseArgs serve --stdio: opts=%+v err=%v", opts, err)
	}

	opts, err = parseArgs([]string{"--config", "/tmp/custom.toml", "serve", "--stdio"})
	if err != nil || opts.command != "serve" || !opts.stdio || opts.config != "/tmp/custom.toml" {
		t.Fatalf("parseArgs --config serve --stdio: opts=%+v err=%v", opts, err)
	}

	opts, err = parseArgs([]string{"serve", "--help"})
	if err != nil || !opts.help {
		t.Fatalf("parseArgs serve --help: opts=%+v err=%v", opts, err)
	}

	for _, bad := range [][]string{
		{"serve"},
		{"serve", "--stdio", "extra"},
		{"serve", "--unknown"},
	} {
		if _, err := parseArgs(bad); err == nil {
			t.Errorf("parseArgs(%v) succeeded unexpectedly", bad)
		}
	}
}

func TestReadRPCFrame(t *testing.T) {
	var stream bytes.Buffer
	msg1 := `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	msg2 := `{"jsonrpc":"2.0","id":"two","method":"config.get"}`
	fmt.Fprintf(&stream, "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s", len(msg1), msg1)
	fmt.Fprintf(&stream, "content-length: %d\n\n%s", len(msg2), msg2)

	r := bufio.NewReader(&stream)
	got1, err := readRPCFrame(r)
	if err != nil || string(got1) != msg1 {
		t.Fatalf("frame 1: got=%q err=%v", string(got1), err)
	}
	got2, err := readRPCFrame(r)
	if err != nil || string(got2) != msg2 {
		t.Fatalf("frame 2: got=%q err=%v", string(got2), err)
	}
	if _, err := readRPCFrame(r); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}

	bad := bufio.NewReader(strings.NewReader("Content-Length: notanumber\r\n\r\n{}"))
	if _, err := readRPCFrame(bad); err == nil {
		t.Fatal("expected error for invalid Content-Length")
	}
}

func TestServeConcurrentAndCancelRequest(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "grove.toml")
	started := make(chan struct{})
	client := startTestServe(t, cfgPath, func(s *serveServer) {
		s.beforeDispatch = func(ctx context.Context, method string) error {
			if method == "workspace.scan" {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
	})

	slowCh, _ := client.sendRequestAsync("slow-1", "workspace.scan", map[string]any{})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("slow request did not enter handler")
	}

	// Fast request must complete concurrently while slow-1 is blocked.
	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		TempMediaDir    string `json:"tempMediaDir"`
	}
	client.call("initialize", map[string]any{}, &initRes)
	if initRes.ProtocolVersion != "1" || initRes.TempMediaDir == "" {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}

	// Cancel slow-1 via $/cancelRequest.
	client.sendNotification("$/cancelRequest", map[string]any{"id": "slow-1"})
	select {
	case resp := <-slowCh:
		if resp.Error == nil || resp.Error.Code != rpcCodeCancelled {
			t.Fatalf("expected cancelled error (-32800), got %+v", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled request did not reply")
	}

	// Shutdown must remove tempMediaDir and reject subsequent requests.
	client.call("shutdown", map[string]any{}, nil)
	if _, err := os.Stat(initRes.TempMediaDir); !os.IsNotExist(err) {
		t.Fatalf("expected tempMediaDir %q removed on shutdown, err=%v", initRes.TempMediaDir, err)
	}
	afterShutdown := client.callRaw("config.get", map[string]any{})
	if afterShutdown.Error == nil {
		t.Fatal("expected error for request after shutdown")
	}
}

func TestServeAskPassRoundTrip(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "grove.toml")
	client := startTestServe(t, cfgPath, nil)
	if client.srv.askPass == nil {
		t.Fatal("expected askPass server to be initialized")
	}

	envMap := make(map[string]string)
	for _, kv := range client.srv.askPass.Env() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}
	getenv := func(k string) string { return envMap[k] }

	// 1. Successful secret prompt.
	type helperRes struct {
		handled bool
		code    int
		stdout  string
	}
	done := make(chan helperRes, 1)
	go func() {
		var out bytes.Buffer
		handled, code := gitexec.RunAskPassHelper([]string{"Password for 'https://example.invalid':"}, getenv, &out)
		done <- helperRes{handled: handled, code: code, stdout: out.String()}
	}()

	select {
	case req := <-client.serverReqCh:
		if req.Method != "askpass.prompt" {
			t.Fatalf("expected askpass.prompt, got %q", req.Method)
		}
		var p struct {
			Prompt string `json:"prompt"`
			Secret bool   `json:"secret"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			t.Fatal(err)
		}
		if !p.Secret || !strings.Contains(p.Prompt, "Password") {
			t.Fatalf("unexpected askpass params: %+v", p)
		}
		client.sendClientResponse(req.ID, map[string]any{"value": "super-secret-token", "cancelled": false}, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for askpass.prompt server request")
	}

	res := <-done
	if !res.handled || res.code != 0 || res.stdout != "super-secret-token\n" {
		t.Fatalf("unexpected askpass helper result: %+v", res)
	}
	if strings.Contains(client.stderr.String(), "super-secret-token") {
		t.Fatal("secret leaked into stderr")
	}

	// 2. Cancelled prompt.
	go func() {
		var out bytes.Buffer
		handled, code := gitexec.RunAskPassHelper([]string{"Enter passphrase for key:"}, getenv, &out)
		done <- helperRes{handled: handled, code: code, stdout: out.String()}
	}()
	select {
	case req := <-client.serverReqCh:
		client.sendClientResponse(req.ID, map[string]any{"value": "", "cancelled": true}, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second askpass.prompt")
	}
	res = <-done
	if !res.handled || res.code == 0 || res.stdout != "" {
		t.Fatalf("expected non-zero exit for cancelled askpass, got %+v", res)
	}
}

func TestServeWorkspaceRepoDiffHistoryBranchWorktreeFlowStashHealthConfigAuth(t *testing.T) {
	w := newTestWorkspace(t)
	globalCfg := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

	// Start with an empty config file to also exercise workspace.addRoot & config.save.
	emptyCfgPath := filepath.Join(t.TempDir(), "serve-config.toml")
	client := startTestServe(t, emptyCfgPath, nil)

	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		GroveVersion    string `json:"groveVersion"`
		ConfigPath      string `json:"configPath"`
		TempMediaDir    string `json:"tempMediaDir"`
	}
	client.call("initialize", map[string]any{}, &initRes)
	if initRes.ProtocolVersion != "1" || initRes.ConfigPath != emptyCfgPath {
		t.Fatalf("unexpected initialize: %+v", initRes)
	}

	// workspace.addRoot -> workspace.scan -> workspace.refreshRepo
	rootDir := filepath.Dir(filepath.Dir(w.dirty))
	var addRootRes struct {
		Config config.Config `json:"config"`
	}
	client.call("workspace.addRoot", map[string]any{"path": rootDir}, &addRootRes)
	if !slices.Contains(addRootRes.Config.Roots, rootDir) {
		t.Fatalf("root %q not added: %+v", rootDir, addRootRes.Config.Roots)
	}

	var scanRes struct {
		Repos  []model.RepoSummary `json:"repos"`
		Config config.Config       `json:"config"`
	}
	client.call("workspace.scan", map[string]any{}, &scanRes)
	if len(scanRes.Repos) != 2 {
		t.Fatalf("expected 2 repos from scan, got %d", len(scanRes.Repos))
	}

	var refreshRes struct {
		Repo model.RepoSummary `json:"repo"`
	}
	client.call("workspace.refreshRepo", map[string]any{"repoPath": w.dirty}, &refreshRes)
	if refreshRes.Repo.Path != w.dirty || refreshRes.Repo.StagedCount != 1 {
		t.Fatalf("unexpected refreshRepo: %+v", refreshRes.Repo)
	}

	// Watcher notification test (on darwin/windows where RepoWatcher is active).
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if client.srv.watchCoord != nil {
			client.srv.watchCoord.Flush()
		}
		writeFile(t, w.clean, "watch-probe.txt", "hello watcher\n")
		client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"watch-probe.txt"}}, nil)
		deadline := time.After(4 * time.Second)
		gotWatch := false
		for !gotWatch {
			select {
			case n := <-client.notifCh:
				if n.Method == "watcher.repoChanged" {
					var wp struct {
						Path string `json:"path"`
					}
					if json.Unmarshal(n.Params, &wp) == nil && wp.Path == w.clean {
						gotWatch = true
					}
				}
			case <-deadline:
				t.Log("watcher.repoChanged did not fire within 4s (non-fatal on slow FS)")
				gotWatch = true
			}
		}
		client.call("diff.unstage", map[string]any{"repoPath": w.clean, "paths": []string{"watch-probe.txt"}}, nil)
		client.call("diff.discardFiles", map[string]any{"repoPath": w.clean, "paths": []string{"watch-probe.txt"}}, nil)
	}

	// Setup local upstream remote for batchFetch, batchPullFF, diff.push, branch.pull, branch.tagPush.
	remoteDir := filepath.Join(t.TempDir(), "upstream.git")
	seedRepo(t, w.svc, remoteDir)
	// Put remote on a detached HEAD or separate branch so we can push main cleanly, and advance main first.
	writeFile(t, remoteDir, "baseline.go", "package baseline\n\nvar FromRemote = true\n")
	if err := w.svc.Diff.StageFiles(t.Context(), remoteDir, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), remoteDir, diff.CommitOptions{Message: "Upstream advance"}); err != nil {
		t.Fatal(err)
	}
	cleanCfgPath := filepath.Join(w.clean, ".git", "config")
	curCfgBytes, err := os.ReadFile(cleanCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, ".git/config", string(curCfgBytes)+fmt.Sprintf(
		"[remote \"origin\"]\n\turl = %s\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n", remoteDir))

	var batchFetchRes struct {
		Result model.BatchResult `json:"result"`
	}
	client.call("workspace.batchFetch", map[string]any{"paths": []string{w.clean}}, &batchFetchRes)
	if batchFetchRes.Result.Succeeded != 1 {
		t.Fatalf("unexpected batchFetch result: %+v", batchFetchRes.Result)
	}
	// Verify batch.progress notification was emitted.
	gotBatchNotif := false
	for len(client.notifCh) > 0 {
		n := <-client.notifCh
		if n.Method == "batch.progress" {
			var bp struct {
				Done   int    `json:"done"`
				Total  int    `json:"total"`
				Repo   string `json:"repo"`
				Status string `json:"status"`
			}
			if json.Unmarshal(n.Params, &bp) == nil && bp.Done == 1 && bp.Total == 1 && bp.Repo == w.clean && bp.Status == "succeeded" {
				gotBatchNotif = true
			}
		}
	}
	if !gotBatchNotif {
		t.Fatal("expected batch.progress notification from workspace.batchFetch")
	}

	var batchPullRes struct {
		Result model.BatchResult `json:"result"`
	}
	client.call("workspace.batchPullFF", map[string]any{"paths": []string{w.clean}}, &batchPullRes)
	if batchPullRes.Result.Succeeded != 1 {
		t.Fatalf("unexpected batchPullFF result: %+v", batchPullRes.Result)
	}

	var cancelBatchRes struct {
		Cancelled bool `json:"cancelled"`
	}
	client.call("workspace.cancelBatch", map[string]any{}, &cancelBatchRes)

	// repo.loadSnapshot, repo.loadTags, repo.scanOperations
	var snapRes struct {
		Branches      []model.BranchInfo       `json:"Branches"`
		Tags          []model.TagInfo          `json:"Tags"`
		Commits       []model.CommitItem       `json:"Commits"`
		HasMore       bool                     `json:"HasMore"`
		Changes       []model.FileChange       `json:"Changes"`
		Stashes       []model.StashItem        `json:"Stashes"`
		Operation     model.RepoOperationState `json:"Operation"`
		LFS           model.LFSStatus          `json:"LFS"`
		Flow          model.GitFlowConfig      `json:"Flow"`
		HasFlowBranch bool                     `json:"HasFlowBranch"`
		FlowKind      model.GitFlowKind        `json:"FlowKind"`
		FlowName      string                   `json:"FlowName"`
	}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.dirty, "sort": "date", "limit": 10}, &snapRes)
	if len(snapRes.Branches) == 0 || len(snapRes.Commits) == 0 || len(snapRes.Changes) < 3 {
		t.Fatalf("unexpected repo.loadSnapshot: branches=%d commits=%d changes=%d", len(snapRes.Branches), len(snapRes.Commits), len(snapRes.Changes))
	}

	var opsRes struct {
		Operations map[string]model.RepoOperationState `json:"operations"`
	}
	client.call("repo.scanOperations", map[string]any{"paths": []string{w.dirty, w.clean}}, &opsRes)
	if len(opsRes.Operations) != 0 {
		t.Fatalf("expected no active operations, got %+v", opsRes.Operations)
	}

	// diff.listChanges + text diff + diff.stageHunk / diff.discardHunk / diff.commit / diff.getContent
	var changesRes struct {
		Changes []model.FileChange `json:"changes"`
	}
	client.call("diff.listChanges", map[string]any{"repoPath": w.dirty}, &changesRes)
	if len(changesRes.Changes) < 3 {
		t.Fatalf("expected >= 3 changes, got %d", len(changesRes.Changes))
	}

	var textDiffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{
		"repoPath":  w.dirty,
		"path":      "baseline.go",
		"kind":      "working",
		"staged":    false,
		"highlight": true,
	}, &textDiffRes)
	if textDiffRes.Diff.Kind != model.DiffKindText || len(textDiffRes.Diff.Hunks) == 0 {
		t.Fatalf("unexpected text diff: %+v", textDiffRes.Diff)
	}

	// Stage hunk then unstage hunk, then discard hunk.
	hunk := textDiffRes.Diff.Hunks[0]
	client.call("diff.stageHunk", map[string]any{"repoPath": w.dirty, "path": "baseline.go", "hunk": hunk, "staged": false}, nil)
	var stagedTextDiff struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.dirty, "path": "baseline.go", "staged": true}, &stagedTextDiff)
	if len(stagedTextDiff.Diff.Hunks) == 0 {
		t.Fatal("expected staged hunk after diff.stageHunk")
	}
	client.call("diff.stageHunk", map[string]any{"repoPath": w.dirty, "path": "baseline.go", "hunk": stagedTextDiff.Diff.Hunks[0], "staged": true}, nil)
	client.call("diff.discardHunk", map[string]any{"repoPath": w.dirty, "path": "baseline.go", "hunk": hunk}, nil)

	// diff.getContent (HEAD, index, worktree, and binary)
	var contentRes struct {
		Content  string `json:"content"`
		IsBinary bool   `json:"isBinary"`
	}
	client.call("diff.getContent", map[string]any{"repoPath": w.dirty, "ref": "HEAD", "path": "baseline.go"}, &contentRes)
	if contentRes.IsBinary || !strings.Contains(contentRes.Content, "package baseline") {
		t.Fatalf("unexpected HEAD content: %+v", contentRes)
	}
	client.call("diff.getContent", map[string]any{"repoPath": w.dirty, "ref": ":", "path": "staged.go"}, &contentRes)
	if contentRes.IsBinary || !strings.Contains(contentRes.Content, "Staged = true") {
		t.Fatalf("unexpected index content: %+v", contentRes)
	}
	client.call("diff.getContent", map[string]any{"repoPath": w.dirty, "ref": "", "path": "untracked.go"}, &contentRes)
	if contentRes.IsBinary || !strings.Contains(contentRes.Content, "Untracked = true") {
		t.Fatalf("unexpected worktree content: %+v", contentRes)
	}

	// CSV table diff + PNG image diff (zero base64!) + lazy diff.computePixel.
	writeFile(t, w.clean, "items.csv", "id,name,cost\n1,sword,10\n2,shield,20\n")
	oldPNG := makePNGBytes(t, 4, 4, color.RGBA{R: 10, G: 20, B: 30, A: 255}, nil, color.RGBA{})
	if err := os.WriteFile(filepath.Join(w.clean, "sprite.png"), oldPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"items.csv", "sprite.png"}}, nil)
	var c1Res struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Add media fixtures"}, &c1Res)
	if c1Res.Hash == "" {
		t.Fatal("expected commit hash")
	}

	// Binary check on sprite.png via diff.getContent
	client.call("diff.getContent", map[string]any{"repoPath": w.clean, "ref": "HEAD", "path": "sprite.png"}, &contentRes)
	if !contentRes.IsBinary || contentRes.Content != "" {
		t.Fatalf("expected binary content indicator, got %+v", contentRes)
	}

	// Modify CSV and PNG in worktree.
	writeFile(t, w.clean, "items.csv", "id,name,cost\n1,sword,15\n2,shield,20\n3,potion,5\n")
	newPNG := makePNGBytes(t, 4, 4, color.RGBA{R: 10, G: 20, B: 30, A: 255}, &image.Point{X: 1, Y: 1}, color.RGBA{R: 250, G: 0, B: 0, A: 255})
	if err := os.WriteFile(filepath.Join(w.clean, "sprite.png"), newPNG, 0o644); err != nil {
		t.Fatal(err)
	}

	// CSV table diff
	var csvDiffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "items.csv"}, &csvDiffRes)
	if csvDiffRes.Diff.Kind != model.DiffKindTable || csvDiffRes.Diff.Table == nil || len(csvDiffRes.Diff.Table.Sheets) == 0 {
		t.Fatalf("expected table diff for CSV, got %+v", csvDiffRes.Diff)
	}

	// PNG image diff: default skipPixelDiff=true, ZERO base64 in JSON, files inside tempMediaDir.
	var imgDiffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	rawImgJSON := client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "sprite.png"}, &imgDiffRes)
	if strings.Contains(string(rawImgJSON), `"Data"`) || strings.Contains(string(rawImgJSON), `"DiffPNG"`) {
		t.Fatalf("image diff JSON must not embed raw bytes/base64: %s", string(rawImgJSON))
	}
	if imgDiffRes.Diff.Kind != model.DiffKindImage || imgDiffRes.Diff.Image == nil {
		t.Fatalf("expected image diff, got %+v", imgDiffRes.Diff)
	}
	img := imgDiffRes.Diff.Image
	if img.OldPath == "" || img.NewPath == "" || img.DiffPNGPath != "" {
		t.Fatalf("expected OldPath & NewPath set and lazy DiffPNGPath empty, got %+v", img)
	}
	if !strings.HasPrefix(img.OldPath, initRes.TempMediaDir) || !strings.HasPrefix(img.NewPath, initRes.TempMediaDir) {
		t.Fatalf("image temp paths outside tempMediaDir %q: old=%q new=%q", initRes.TempMediaDir, img.OldPath, img.NewPath)
	}
	if gotOld, err := os.ReadFile(img.OldPath); err != nil || !bytes.Equal(gotOld, oldPNG) {
		t.Fatalf("old media file mismatch: err=%v", err)
	}
	if gotNew, err := os.ReadFile(img.NewPath); err != nil || !bytes.Equal(gotNew, newPNG) {
		t.Fatalf("new media file mismatch: err=%v", err)
	}
	if img.Old == nil || img.Old.Width != 4 || img.Old.Height != 4 || img.New == nil || img.New.Format != "png" {
		t.Fatalf("unexpected image side metadata: old=%+v new=%+v", img.Old, img.New)
	}

	// Lazy diff.computePixel
	var pixelRes struct {
		DiffPNGPath    string  `json:"diffPngPath"`
		ChangedPixels  int     `json:"changedPixels"`
		TotalPixels    int     `json:"totalPixels"`
		ChangedPercent float64 `json:"changedPercent"`
	}
	client.call("diff.computePixel", map[string]any{"repoPath": w.clean, "path": "sprite.png"}, &pixelRes)
	if pixelRes.ChangedPixels != 1 || pixelRes.TotalPixels != 16 || pixelRes.DiffPNGPath == "" {
		t.Fatalf("unexpected computePixel result: %+v", pixelRes)
	}
	if !strings.HasPrefix(pixelRes.DiffPNGPath, initRes.TempMediaDir) {
		t.Fatalf("diffPngPath outside tempMediaDir: %q", pixelRes.DiffPNGPath)
	}
	if diffBytes, err := os.ReadFile(pixelRes.DiffPNGPath); err != nil || !bytes.HasPrefix(diffBytes, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("diffPngPath is not a valid PNG: err=%v", err)
	}

	// Stage & commit media edits, then test commit files & range files & commit/range diff & history.
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"items.csv", "sprite.png"}}, nil)
	var c2Res struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Update CSV and sprite"}, &c2Res)

	var commitFilesRes struct {
		Files []model.FileChange `json:"files"`
	}
	client.call("diff.getCommitFiles", map[string]any{"repoPath": w.clean, "commitHash": c2Res.Hash}, &commitFilesRes)
	if len(commitFilesRes.Files) != 2 {
		t.Fatalf("expected 2 commit files, got %d", len(commitFilesRes.Files))
	}

	var rangeFilesRes struct {
		Files []model.FileChange `json:"files"`
	}
	client.call("diff.getRangeFiles", map[string]any{"repoPath": w.clean, "refA": c1Res.Hash, "refB": c2Res.Hash}, &rangeFilesRes)
	if len(rangeFilesRes.Files) != 2 {
		t.Fatalf("expected 2 range files, got %d", len(rangeFilesRes.Files))
	}

	// diff.getFile kind=commit & kind=range
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "items.csv", "kind": "commit", "commitHash": c2Res.Hash}, &csvDiffRes)
	if csvDiffRes.Diff.Kind != model.DiffKindTable {
		t.Fatalf("expected table diff for commit CSV, got %+v", csvDiffRes.Diff)
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "items.csv", "kind": "range", "refA": c1Res.Hash, "refB": c2Res.Hash}, &csvDiffRes)
	if csvDiffRes.Diff.Kind != model.DiffKindTable {
		t.Fatalf("expected table diff for range CSV, got %+v", csvDiffRes.Diff)
	}

	// history.listCommits (pagination) & history.searchCommits
	var histRes struct {
		Commits []model.CommitItem `json:"commits"`
		HasMore bool               `json:"hasMore"`
	}
	client.call("history.listCommits", map[string]any{"repoPath": w.clean, "sort": "topo", "limit": 1, "skip": 0}, &histRes)
	if len(histRes.Commits) != 1 || !histRes.HasMore {
		t.Fatalf("expected paginated history (1 commit, hasMore=true), got len=%d hasMore=%v", len(histRes.Commits), histRes.HasMore)
	}
	var searchRes struct {
		Commits []model.CommitItem `json:"commits"`
	}
	client.call("history.searchCommits", map[string]any{"repoPath": w.clean, "query": "sprite"}, &searchRes)
	if len(searchRes.Commits) != 1 || searchRes.Commits[0].Hash != c2Res.Hash {
		t.Fatalf("unexpected history search: %+v", searchRes.Commits)
	}

	// diff.buildMRURL (using an https remote in a temp repo)
	mrRepo := filepath.Join(t.TempDir(), "mr-repo")
	seedRepo(t, w.svc, mrRepo)
	mrCfgBytes, err := os.ReadFile(filepath.Join(mrRepo, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, mrRepo, ".git/config", string(mrCfgBytes)+"[remote \"origin\"]\n\turl = https://github.com/acme/grove.git\n")
	client.call("branch.create", map[string]any{"repoPath": mrRepo, "name": "feat/rpc", "checkout": true}, nil)
	var mrRes struct {
		URL string `json:"url"`
	}
	client.call("diff.buildMRURL", map[string]any{"repoPath": mrRepo, "branch": "main"}, &mrRes)
	if !strings.Contains(mrRes.URL, "github.com/acme/grove/compare/main...feat%2Frpc") {
		t.Fatalf("unexpected MR URL: %q", mrRes.URL)
	}

	// Branches: create, checkout, stashAndSwitch, rename, merge, rebase, fastForward, cherryPick, tags, delete.
	client.call("branch.create", map[string]any{"repoPath": w.clean, "name": "topic-a", "checkout": true}, nil)
	writeFile(t, w.clean, "topic.txt", "from topic\n")
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"topic.txt"}}, nil)
	var topicCommit struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Topic commit"}, &topicCommit)

	// Make worktree dirty, then stashAndSwitch with reapplyStash=true carries edits and drops auto-stash.
	writeFile(t, w.clean, "carry-rpc.txt", "carry via rpc\n")
	var reapplyRes struct {
		Outcome groveapp.CheckoutOutcome `json:"outcome"`
	}
	client.call("branch.stashAndSwitch", map[string]any{"repoPath": w.clean, "target": "main", "reapplyStash": true}, &reapplyRes)
	if !reapplyRes.Outcome.Reapplied || reapplyRes.Outcome.HasConflicts {
		t.Fatalf("expected clean reapply outcome, got %+v", reapplyRes.Outcome)
	}
	if data, err := os.ReadFile(filepath.Join(w.clean, "carry-rpc.txt")); err != nil || string(data) != "carry via rpc\n" {
		t.Fatalf("reapplied carry-rpc.txt = %q, err = %v", data, err)
	}
	client.call("diff.discardFiles", map[string]any{"repoPath": w.clean, "paths": []string{"carry-rpc.txt"}}, nil)
	client.call("branch.checkout", map[string]any{"repoPath": w.clean, "target": "topic-a"}, nil)

	// Make worktree dirty, then stashAndSwitch back to main (reapplyStash omitted -> keeps stash).
	writeFile(t, w.clean, "dirty-switch.txt", "wip\n")
	client.call("branch.stashAndSwitch", map[string]any{"repoPath": w.clean, "target": "main", "stashMessage": "auto switch wip"}, nil)

	// Stash list, files, apply, pop, drop, create.
	var stashListRes struct {
		Stashes []model.StashItem `json:"stashes"`
	}
	client.call("stash.list", map[string]any{"repoPath": w.clean}, &stashListRes)
	if len(stashListRes.Stashes) != 1 {
		t.Fatalf("expected 1 stash after stashAndSwitch, got %d", len(stashListRes.Stashes))
	}
	var stashFilesRes struct {
		Files []model.FileChange `json:"files"`
	}
	client.call("stash.files", map[string]any{"repoPath": w.clean, "ref": "stash@{0}"}, &stashFilesRes)
	if len(stashFilesRes.Files) == 0 {
		t.Fatal("expected stash files")
	}
	var stashDiffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "dirty-switch.txt", "kind": "stash", "stashRef": "stash@{0}"}, &stashDiffRes)
	client.call("stash.pop", map[string]any{"repoPath": w.clean, "ref": "stash@{0}"}, nil)
	client.call("stash.create", map[string]any{"repoPath": w.clean, "message": "manual stash", "includeUntracked": true}, nil)
	client.call("stash.apply", map[string]any{"repoPath": w.clean, "ref": "stash@{0}"}, nil)
	client.call("stash.drop", map[string]any{"repoPath": w.clean, "ref": "stash@{0}"}, nil)
	client.call("diff.discardFiles", map[string]any{"repoPath": w.clean, "paths": []string{"dirty-switch.txt"}}, nil)

	// Rename, fastForward, merge, cherryPick, delete, tagCreate/loadTags/tagDelete.
	client.call("branch.rename", map[string]any{"repoPath": w.clean, "oldName": "topic-a", "newName": "topic-renamed"}, nil)
	client.call("branch.create", map[string]any{"repoPath": w.clean, "name": "ff-target", "checkout": false}, nil)
	client.call("branch.fastForward", map[string]any{"repoPath": w.clean, "branch": "ff-target", "target": "topic-renamed"}, nil)
	client.call("branch.merge", map[string]any{"repoPath": w.clean, "source": "topic-renamed", "noFF": true}, nil)
	client.call("branch.delete", map[string]any{"repoPath": w.clean, "name": "topic-renamed"}, nil)
	client.call("branch.delete", map[string]any{"repoPath": w.clean, "name": "ff-target"}, nil)

	// Create branch for rebase + cherryPick.
	client.call("branch.create", map[string]any{"repoPath": w.clean, "name": "side", "checkout": true}, nil)
	writeFile(t, w.clean, "side.txt", "side line\n")
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"side.txt"}}, nil)
	var sideCommit struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Side commit"}, &sideCommit)
	client.call("branch.checkout", map[string]any{"repoPath": w.clean, "target": "main"}, nil)
	client.call("branch.rebase", map[string]any{"repoPath": w.clean, "branch": "side", "onto": "main"}, nil)
	client.call("branch.checkout", map[string]any{"repoPath": w.clean, "target": "main"}, nil)
	client.call("branch.cherryPick", map[string]any{"repoPath": w.clean, "commitHash": sideCommit.Hash}, nil)
	client.call("branch.delete", map[string]any{"repoPath": w.clean, "name": "side", "force": true}, nil)

	// Conflict -> abortOp check.
	client.call("branch.create", map[string]any{"repoPath": w.clean, "name": "conflict-branch", "checkout": true}, nil)
	writeFile(t, w.clean, "conflict.txt", "branch version\n")
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"conflict.txt"}}, nil)
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Conflict branch change"}, nil)
	client.call("branch.checkout", map[string]any{"repoPath": w.clean, "target": "main"}, nil)
	writeFile(t, w.clean, "conflict.txt", "main version\n")
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"conflict.txt"}}, nil)
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Main change"}, nil)
	var mergeConflictRes struct {
		Result model.BranchOpResult `json:"result"`
	}
	client.call("branch.merge", map[string]any{"repoPath": w.clean, "source": "conflict-branch"}, &mergeConflictRes)
	if !mergeConflictRes.Result.HasConflicts {
		t.Fatalf("expected merge conflict, got %+v", mergeConflictRes.Result)
	}
	client.call("repo.scanOperations", map[string]any{"paths": []string{w.clean}}, &opsRes)
	mergeOp := opsRes.Operations[w.clean]
	if !mergeOp.InProgress || !mergeOp.HasConflicts || mergeOp.CurrentSHA == "" || mergeOp.CurrentSubject != "Conflict branch change" || mergeOp.OursLabel != "HEAD (main)" {
		t.Fatalf("expected merge conflict metadata in scanOperations, got %+v", mergeOp)
	}
	var conflictDiffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "conflict.txt", "status": "U", "highlight": true}, &conflictDiffRes)
	if conflictDiffRes.Diff.Conflict == nil || conflictDiffRes.Diff.Conflict.Code != "AA" || len(conflictDiffRes.Diff.Conflict.Regions) != 1 || conflictDiffRes.Diff.Conflict.WorkingMarkers != 1 {
		t.Fatalf("expected AA ConflictDiff from diff.getFile, got %+v", conflictDiffRes.Diff.Conflict)
	}
	client.call("branch.resolveConflict", map[string]any{"repoPath": w.clean, "path": "conflict.txt", "resolution": "theirs"}, nil)
	opsRes.Operations = nil
	client.call("repo.scanOperations", map[string]any{"paths": []string{w.clean}}, &opsRes)
	if !opsRes.Operations[w.clean].InProgress || opsRes.Operations[w.clean].HasConflicts {
		t.Fatalf("expected conflict resolved before abort, got %+v", opsRes.Operations)
	}
	client.call("branch.abortOp", map[string]any{"repoPath": w.clean}, nil)
	client.call("branch.rebase", map[string]any{"repoPath": w.clean, "onto": "conflict-branch"}, &mergeConflictRes)
	if !mergeConflictRes.Result.HasConflicts {
		t.Fatalf("expected rebase conflict, got %+v", mergeConflictRes.Result)
	}
	var skipRes struct {
		Result model.BranchOpResult `json:"result"`
	}
	client.call("branch.skipOp", map[string]any{"repoPath": w.clean}, &skipRes)
	if skipRes.Result.HasConflicts {
		t.Fatalf("expected skipOp to finish rebase, got %+v", skipRes.Result)
	}
	client.call("branch.delete", map[string]any{"repoPath": w.clean, "name": "conflict-branch", "force": true}, nil)

	// Tags
	client.call("branch.tagCreate", map[string]any{"repoPath": w.clean, "name": "v0.1.0", "message": "Release 0.1.0"}, nil)
	var tagsRes struct {
		Tags []model.TagInfo `json:"tags"`
	}
	client.call("repo.loadTags", map[string]any{"repoPath": w.clean}, &tagsRes)
	if len(tagsRes.Tags) != 1 || tagsRes.Tags[0].Name != "v0.1.0" {
		t.Fatalf("unexpected tags: %+v", tagsRes.Tags)
	}
	client.call("branch.tagDelete", map[string]any{"repoPath": w.clean, "name": "v0.1.0"}, nil)

	// Worktree: list, create, safeRemove.
	wtPath := filepath.Join(t.TempDir(), "wt-feature")
	var wtCreateRes struct {
		Worktree model.WorktreeInfo `json:"worktree"`
	}
	client.call("worktree.create", map[string]any{
		"repoPath":  w.clean,
		"branch":    "wt-branch",
		"path":      wtPath,
		"newBranch": true,
	}, &wtCreateRes)
	var wtListRes struct {
		Worktrees []model.WorktreeInfo `json:"worktrees"`
	}
	client.call("worktree.list", map[string]any{"repoPath": w.clean}, &wtListRes)
	if len(wtListRes.Worktrees) != 2 {
		t.Fatalf("expected 2 worktrees, got %d", len(wtListRes.Worktrees))
	}
	client.call("worktree.safeRemove", map[string]any{"repoPath": w.clean, "worktreePath": wtCreateRes.Worktree.Path, "deleteBranch": true}, nil)

	// Git Flow: detect, init, start, finish.
	var flowDetect struct {
		Config model.GitFlowConfig `json:"config"`
	}
	client.call("gitflow.detect", map[string]any{"repoPath": w.clean}, &flowDetect)
	if flowDetect.Config.Initialized {
		t.Fatal("expected gitflow uninitialized initially")
	}
	client.call("gitflow.init", map[string]any{
		"repoPath": w.clean,
		"config": model.GitFlowConfig{
			ProductionBranch: "main",
			DevelopBranch:    "develop",
			FeaturePrefix:    "feature/",
			ReleasePrefix:    "release/",
			HotfixPrefix:     "hotfix/",
			TagPrefix:        "v",
		},
	}, &flowDetect)
	if !flowDetect.Config.Initialized {
		t.Fatalf("expected gitflow initialized: %+v", flowDetect.Config)
	}
	client.call("gitflow.start", map[string]any{"repoPath": w.clean, "kind": "feature", "name": "demo"}, nil)
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean}, &snapRes)
	if !snapRes.HasFlowBranch || snapRes.FlowKind != model.FlowFeature || snapRes.FlowName != "demo" {
		t.Fatalf("expected active flow feature/demo in snapshot, got has=%v kind=%q name=%q", snapRes.HasFlowBranch, snapRes.FlowKind, snapRes.FlowName)
	}
	writeFile(t, w.clean, "flow.txt", "gitflow feature\n")
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"flow.txt"}}, nil)
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Feature work"}, nil)
	client.call("gitflow.finish", map[string]any{"repoPath": w.clean, "kind": "feature", "name": "demo", "deleteBranch": true}, nil)

	// LFS: status (always works whether or not git-lfs is installed; track/untrack/files/locks/prune when installed).
	var lfsStatusRes struct {
		Status model.LFSStatus `json:"status"`
	}
	client.call("lfs.status", map[string]any{"repoPath": w.clean}, &lfsStatusRes)
	if lfsStatusRes.Status.Installed {
		client.call("lfs.track", map[string]any{"repoPath": w.clean, "pattern": "*.psd"}, nil)
		client.call("lfs.status", map[string]any{"repoPath": w.clean}, &lfsStatusRes)
		if !lfsStatusRes.Status.Enabled || !slices.Contains(lfsStatusRes.Status.TrackedPatterns, "*.psd") {
			t.Fatalf("expected *.psd tracked in LFS status: %+v", lfsStatusRes.Status)
		}
		client.call("lfs.files", map[string]any{"repoPath": w.clean}, nil)
		client.call("lfs.prune", map[string]any{"repoPath": w.clean, "dryRun": true}, nil)
		client.call("lfs.untrack", map[string]any{"repoPath": w.clean, "pattern": "*.psd"}, nil)
		client.call("diff.discardFiles", map[string]any{"repoPath": w.clean, "paths": []string{".gitattributes"}}, nil)
	}

	// Health: inspect & apply (dryRun).
	var healthInspect struct {
		Report model.HealthReport `json:"report"`
	}
	client.call("health.inspect", map[string]any{"repoPath": w.dirty}, &healthInspect)
	if healthInspect.Report.RepoPath != w.dirty {
		t.Fatalf("unexpected health.inspect: %+v", healthInspect.Report)
	}
	var healthApply struct {
		Result model.MaintenanceResult `json:"result"`
	}
	client.call("health.apply", map[string]any{
		"repoPath": w.dirty,
		"options":  model.MaintenanceOptions{DryRun: true, CleanAgentRefs: true},
	}, &healthApply)
	if !healthApply.Result.DryRun {
		t.Fatalf("unexpected health.apply: %+v", healthApply.Result)
	}

	// Config: get & save.
	var cfgGetRes struct {
		Config     config.Config `json:"config"`
		ConfigPath string        `json:"configPath"`
	}
	client.call("config.get", map[string]any{}, &cfgGetRes)
	cfgGetRes.Config.MaxScanDepth = 5
	var cfgSaveRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.save", map[string]any{"config": cfgGetRes.Config}, &cfgSaveRes)
	if cfgSaveRes.Config.MaxScanDepth != 5 {
		t.Fatalf("config.save did not persist MaxScanDepth=5: %+v", cfgSaveRes.Config)
	}

	// Auth: toolchainStatus, identityGet/Set, credentialsStore/List/Delete (file store in isolated temp GIT_CONFIG_GLOBAL), sshKeyGenerate/List/Test.
	var tcRes struct {
		Toolchain toolchainStatusDTO `json:"toolchain"`
	}
	client.call("auth.toolchainStatus", map[string]any{}, &tcRes)
	if tcRes.Toolchain.GitPath == "" {
		t.Fatalf("expected resolved GitPath in toolchainStatus: %+v", tcRes.Toolchain)
	}

	client.call("auth.identitySet", map[string]any{"name": "Sidecar Tester", "email": "sidecar@example.invalid"}, nil)
	var idRes struct {
		Identity struct {
			Name  string `json:"Name"`
			Email string `json:"Email"`
		} `json:"identity"`
	}
	client.call("auth.identityGet", map[string]any{}, &idRes)
	if idRes.Identity.Name != "Sidecar Tester" || idRes.Identity.Email != "sidecar@example.invalid" {
		t.Fatalf("unexpected identity: %+v", idRes.Identity)
	}

	// Configure an isolated file-backed git credential helper in the temp global gitconfig.
	credFile := filepath.Join(t.TempDir(), "git-credentials")
	if err := os.WriteFile(globalCfg, []byte(fmt.Sprintf("[user]\n\tname = Sidecar Tester\n\temail = sidecar@example.invalid\n[credential]\n\thelper = store --file=%s\n", filepath.ToSlash(credFile))), 0o600); err != nil {
		t.Fatal(err)
	}
	client.call("auth.credentialsStore", map[string]any{
		"url":      "https://git.example.invalid",
		"username": "alice",
		"password": "pat-secret-value",
	}, nil)
	var credListRes struct {
		Helper struct {
			Helper string `json:"Helper"`
		} `json:"helper"`
		Entries []struct {
			Found    bool   `json:"Found"`
			Host     string `json:"Host"`
			Username string `json:"Username"`
		} `json:"entries"`
	}
	client.call("auth.credentialsList", map[string]any{"host": "git.example.invalid"}, &credListRes)
	if len(credListRes.Entries) != 1 || !credListRes.Entries[0].Found || credListRes.Entries[0].Username != "alice" {
		t.Fatalf("unexpected credentialsList after store: %+v", credListRes)
	}
	client.call("auth.credentialsDelete", map[string]any{"url": "https://git.example.invalid", "username": "alice"}, nil)
	client.call("auth.credentialsList", map[string]any{"host": "git.example.invalid"}, &credListRes)
	if len(credListRes.Entries) != 1 || credListRes.Entries[0].Found {
		t.Fatalf("expected credential deleted, got %+v", credListRes)
	}

	sshDir := t.TempDir()
	var sshGenRes struct {
		Key struct {
			Name      string `json:"Name"`
			KeyType   string `json:"KeyType"`
			PublicKey string `json:"PublicKey"`
		} `json:"key"`
	}
	client.call("auth.sshKeyGenerate", map[string]any{
		"name":    "id_test_ed25519",
		"comment": "sidecar@example.invalid",
		"dir":     sshDir,
	}, &sshGenRes)
	if sshGenRes.Key.Name != "id_test_ed25519" || sshGenRes.Key.KeyType != "ssh-ed25519" {
		t.Fatalf("unexpected generated SSH key: %+v", sshGenRes.Key)
	}
	var sshListRes struct {
		Keys []struct {
			Name string `json:"Name"`
		} `json:"keys"`
	}
	client.call("auth.sshKeysList", map[string]any{"dir": sshDir}, &sshListRes)
	if len(sshListRes.Keys) != 1 || sshListRes.Keys[0].Name != "id_test_ed25519" {
		t.Fatalf("unexpected sshKeysList: %+v", sshListRes.Keys)
	}
	if resp := client.callRaw("auth.sshKeyTest", map[string]any{"host": "-invalid-host"}); resp.Error == nil {
		t.Fatal("expected error for invalid ssh host")
	}

	// Unknown method returns -32601.
	if resp := client.callRaw("does.notExist", map[string]any{}); resp.Error == nil || resp.Error.Code != rpcCodeMethodNotFound {
		t.Fatalf("expected method not found (-32601), got %+v", resp)
	}

	// Clean shutdown cleans tempMediaDir.
	client.call("shutdown", map[string]any{}, nil)
	if _, err := os.Stat(initRes.TempMediaDir); !os.IsNotExist(err) {
		t.Fatalf("expected tempMediaDir removed on shutdown, err=%v", err)
	}
}

func seedBareRemote(t *testing.T, path string) {
	t.Helper()
	for _, dir := range []string{"objects", "refs/heads"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, path, "HEAD", "ref: refs/heads/main\n")
	writeFile(t, path, "config", "[core]\n\trepositoryformatversion = 0\n\tbare = true\n")
}

func TestServeDiffFullFileAndPreview(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	// Build a >= 550 line Go file so PublishPreview fires before Tree-sitter highlighting.
	var oldSrc, newSrc strings.Builder
	oldSrc.WriteString("package large\n\n")
	newSrc.WriteString("package large\n\n")
	for i := 1; i <= 560; i++ {
		line := fmt.Sprintf("func fn%03d() int { return %d }\n", i, i)
		oldSrc.WriteString(line)
		if i == 280 {
			newSrc.WriteString("func fn280() int { return 99999 }\n")
		} else {
			newSrc.WriteString(line)
		}
	}
	writeFile(t, w.clean, "large.go", oldSrc.String())
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"large.go"}}, nil)
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Add large.go"}, nil)
	writeFile(t, w.clean, "large.go", newSrc.String())

	// Drain any prior notifications.
	for len(client.notifCh) > 0 {
		<-client.notifCh
	}

	// 1. highlight=true, fullFile=false: emits diff.preview and strips full-file fields & Raw.
	reqID := "diff-preview-1"
	ch, _ := client.sendRequestAsync(reqID, "diff.getFile", map[string]any{
		"repoPath":  w.clean,
		"path":      "large.go",
		"kind":      "working",
		"staged":    false,
		"highlight": true,
		"fullFile":  false,
	})
	var resp rpcMessage
	select {
	case resp = <-ch:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for diff.getFile")
	}
	if resp.Error != nil {
		t.Fatalf("diff.getFile failed: %+v", resp.Error)
	}

	rawCompact := string(resp.Result)
	for _, forbidden := range []string{`"OldLines"`, `"NewLines"`, `"OldTokens"`, `"NewTokens"`, `"Raw"`} {
		if strings.Contains(rawCompact, forbidden) {
			t.Fatalf("compact diff.getFile JSON must omit %s (size=%d)", forbidden, len(rawCompact))
		}
	}
	var compactRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	if err := json.Unmarshal(resp.Result, &compactRes); err != nil {
		t.Fatalf("unmarshal compact diff: %v", err)
	}
	if len(compactRes.Diff.Hunks) == 0 {
		t.Fatal("expected hunks in compact diff")
	}
	hasTokens := false
	for _, h := range compactRes.Diff.Hunks {
		for _, l := range h.Lines {
			if len(l.Tokens) > 0 {
				hasTokens = true
				break
			}
		}
	}
	if !hasTokens {
		t.Fatal("expected syntax tokens on hunk lines in compact diff")
	}

	// Verify diff.preview notification was emitted for this requestId with stripped DTO.
	sawPreview := false
	for len(client.notifCh) > 0 {
		n := <-client.notifCh
		if n.Method != "diff.preview" {
			continue
		}
		var preview struct {
			RequestID string      `json:"requestId"`
			RepoPath  string      `json:"repoPath"`
			Path      string      `json:"path"`
			Diff      FileDiffDTO `json:"diff"`
		}
		if err := json.Unmarshal(n.Params, &preview); err != nil {
			t.Fatalf("unmarshal diff.preview: %v", err)
		}
		if preview.RequestID == reqID && preview.RepoPath == w.clean && preview.Path == "large.go" && len(preview.Diff.Hunks) > 0 {
			if len(preview.Diff.OldLines) != 0 || len(preview.Diff.NewLines) != 0 || preview.Diff.Raw != "" {
				t.Fatalf("diff.preview must strip full-file fields when fullFile=false: %+v", preview.Diff)
			}
			sawPreview = true
		}
	}
	if !sawPreview {
		t.Fatal("expected diff.preview notification for uncached large highlighted diff")
	}

	// 2. Second identical call hits diffCache and must NOT emit another diff.preview.
	var cachedRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{
		"repoPath":  w.clean,
		"path":      "large.go",
		"kind":      "working",
		"staged":    false,
		"highlight": true,
		"fullFile":  false,
	}, &cachedRes)
	if len(cachedRes.Diff.Hunks) != len(compactRes.Diff.Hunks) {
		t.Fatalf("cached diff hunk count mismatch: got %d want %d", len(cachedRes.Diff.Hunks), len(compactRes.Diff.Hunks))
	}
	for len(client.notifCh) > 0 {
		if n := <-client.notifCh; n.Method == "diff.preview" {
			t.Fatal("unexpected diff.preview notification on cache hit")
		}
	}

	// 3. highlight=true, fullFile=true includes OldLines/NewLines/OldTokens/NewTokens/Raw.
	var fullRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{
		"repoPath":  w.clean,
		"path":      "large.go",
		"kind":      "working",
		"staged":    false,
		"highlight": true,
		"fullFile":  true,
	}, &fullRes)
	if len(fullRes.Diff.OldLines) < 560 || len(fullRes.Diff.NewLines) < 560 || len(fullRes.Diff.OldTokens) == 0 || len(fullRes.Diff.NewTokens) == 0 || fullRes.Diff.Raw == "" {
		t.Fatalf("expected fullFile=true diff to include OldLines/NewLines/OldTokens/NewTokens/Raw, got old=%d new=%d oldTok=%d newTok=%d rawLen=%d",
			len(fullRes.Diff.OldLines), len(fullRes.Diff.NewLines), len(fullRes.Diff.OldTokens), len(fullRes.Diff.NewTokens), len(fullRes.Diff.Raw))
	}

	// 4. contextLines >= 100000 also acts as fullFile=true.
	var hugeCtxRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{
		"repoPath":     w.clean,
		"path":         "large.go",
		"kind":         "working",
		"staged":       false,
		"highlight":    true,
		"fullFile":     false,
		"contextLines": 100000,
	}, &hugeCtxRes)
	if len(hugeCtxRes.Diff.OldLines) < 560 || len(hugeCtxRes.Diff.NewLines) < 560 {
		t.Fatalf("expected contextLines>=100000 to include full-file lines, got old=%d new=%d", len(hugeCtxRes.Diff.OldLines), len(hugeCtxRes.Diff.NewLines))
	}
}

func TestServeCachesAndInvalidation(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		// Disable FS watcher so disk mutations test explicit cache hit & invalidation deterministically.
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	// Configure a local bare remote on w.clean and push main so ahead/behind tracking works.
	bareRemote := filepath.Join(t.TempDir(), "origin.git")
	seedBareRemote(t, bareRemote)
	cfgBytes, err := os.ReadFile(filepath.Join(w.clean, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, ".git/config", string(cfgBytes)+fmt.Sprintf(
		"[remote \"origin\"]\n\turl = %s\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n", bareRemote))
	client.call("diff.push", map[string]any{"repoPath": w.clean, "remote": "origin", "branch": "main", "setUpstream": true}, nil)

	// Create a tag, then verify includeTags=false skips loading tags on cold snapshot.
	client.call("branch.tagCreate", map[string]any{"repoPath": w.clean, "name": "v0.1.0", "message": "init tag"}, nil)

	type snapshotResp struct {
		Branches []model.BranchInfo `json:"Branches"`
		Tags     []model.TagInfo    `json:"Tags"`
		Commits  []model.CommitItem `json:"Commits"`
		Changes  []model.FileChange `json:"Changes"`
	}
	var snap snapshotResp
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50}, &snap)
	if len(snap.Tags) != 0 {
		t.Fatalf("expected empty tags when includeTags=false and tagCache cold, got %+v", snap.Tags)
	}
	if len(snap.Changes) != 0 {
		t.Fatalf("expected clean repo changes=0, got %+v", snap.Changes)
	}

	// Load tags -> populates tagCache -> subsequent repo.loadSnapshot returns cached tags immediately.
	var tagsRes struct {
		Tags []model.TagInfo `json:"tags"`
	}
	client.call("repo.loadTags", map[string]any{"repoPath": w.clean}, &tagsRes)
	if len(tagsRes.Tags) != 1 || tagsRes.Tags[0].Name != "v0.1.0" {
		t.Fatalf("unexpected tags: %+v", tagsRes.Tags)
	}

	// Mutate working tree directly on disk (bypassing RPC & watcher) to prove snapshot cache hit does not spawn Git.
	writeFile(t, w.clean, "cache-probe.txt", "version-1\n")
	snap = snapshotResp{}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50}, &snap)
	if len(snap.Changes) != 0 {
		t.Fatalf("expected cached snapshot (0 changes) without Git call, got %d changes", len(snap.Changes))
	}
	if len(snap.Tags) != 1 || snap.Tags[0].Name != "v0.1.0" {
		t.Fatalf("expected cached tags returned immediately on snapshot hit, got %+v", snap.Tags)
	}

	// forceRefresh=true bypasses cache and picks up the on-disk change.
	snap = snapshotResp{}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50, "forceRefresh": true}, &snap)
	if len(snap.Changes) != 1 || snap.Changes[0].Path != "cache-probe.txt" {
		t.Fatalf("expected forceRefresh snapshot to see cache-probe.txt, got %+v", snap.Changes)
	}

	// diff.getFile caches result; mutating disk directly still returns cached diff until invalidated.
	var diffRes struct {
		Diff FileDiffDTO `json:"diff"`
	}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "cache-probe.txt", "highlight": true}, &diffRes)
	if len(diffRes.Diff.Hunks) == 0 || !strings.Contains(diffRes.Diff.Hunks[0].Lines[0].Text, "version-1") {
		t.Fatalf("unexpected initial diff: %+v", diffRes.Diff)
	}
	writeFile(t, w.clean, "cache-probe.txt", "version-2\n")
	diffRes = struct {
		Diff FileDiffDTO `json:"diff"`
	}{}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "cache-probe.txt", "highlight": true}, &diffRes)
	if len(diffRes.Diff.Hunks) == 0 || !strings.Contains(diffRes.Diff.Hunks[0].Lines[0].Text, "version-1") {
		t.Fatalf("expected diff cache hit returning version-1, got %+v", diffRes.Diff)
	}

	// Watcher onRepoChanged invalidates caches BEFORE emitting watcher.repoChanged.
	client.srv.onRepoChanged(w.clean)
	diffRes = struct {
		Diff FileDiffDTO `json:"diff"`
	}{}
	client.call("diff.getFile", map[string]any{"repoPath": w.clean, "path": "cache-probe.txt", "highlight": true}, &diffRes)
	if len(diffRes.Diff.Hunks) == 0 || !strings.Contains(diffRes.Diff.Hunks[0].Lines[0].Text, "version-2") {
		t.Fatalf("expected fresh diff version-2 after onRepoChanged invalidation, got %+v", diffRes.Diff)
	}

	// Stage & commit -> invalidates caches immediately so new commit and Ahead==1 appear in snapshot.
	client.call("diff.stage", map[string]any{"repoPath": w.clean, "paths": []string{"cache-probe.txt"}}, nil)
	var commitRes struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{"repoPath": w.clean, "message": "Add cache-probe"}, &commitRes)
	if commitRes.Hash == "" {
		t.Fatal("expected commit hash")
	}

	// Populate commitFilesCache and verify hit.
	var cfRes struct {
		Files []model.FileChange `json:"files"`
	}
	client.call("diff.getCommitFiles", map[string]any{"repoPath": w.clean, "commitHash": commitRes.Hash}, &cfRes)
	if len(cfRes.Files) != 1 || cfRes.Files[0].Path != "cache-probe.txt" {
		t.Fatalf("unexpected commit files: %+v", cfRes.Files)
	}
	client.srv.cacheMu.Lock()
	hasCF := client.srv.commitFilesCache.HasKey(makeRepoKey(groveapp.LocalHostID, w.clean), commitRes.Hash)
	client.srv.cacheMu.Unlock()
	if !hasCF {
		t.Fatal("expected diff.getCommitFiles to populate commitFilesCache")
	}

	snap = snapshotResp{}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50}, &snap)
	if len(snap.Commits) == 0 || snap.Commits[0].Hash != commitRes.Hash {
		t.Fatalf("expected snapshot after diff.commit to show %s at HEAD, got %+v", commitRes.Hash, snap.Commits)
	}
	findMainAhead := func(branches []model.BranchInfo) int {
		for _, b := range branches {
			if !b.IsRemote && b.Name == "main" {
				return b.Ahead
			}
		}
		return -1
	}
	if ahead := findMainAhead(snap.Branches); ahead != 1 {
		t.Fatalf("expected main Ahead=1 before push, got %d", ahead)
	}

	// diff.push -> invalidates caches immediately so Ahead drops to 0.
	client.call("diff.push", map[string]any{"repoPath": w.clean, "remote": "origin", "branch": "main"}, nil)
	snap = snapshotResp{}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50}, &snap)
	if ahead := findMainAhead(snap.Branches); ahead != 0 {
		t.Fatalf("expected main Ahead=0 immediately after diff.push, got %d", ahead)
	}

	// branch.create -> invalidates caches immediately so new branch appears in snapshot.
	client.call("branch.create", map[string]any{"repoPath": w.clean, "name": "feat/cache-invalidation", "checkout": false}, nil)
	snap = snapshotResp{}
	client.call("repo.loadSnapshot", map[string]any{"repoPath": w.clean, "sort": "date", "limit": 50}, &snap)
	foundBranch := false
	for _, b := range snap.Branches {
		if !b.IsRemote && b.Name == "feat/cache-invalidation" {
			foundBranch = true
			break
		}
	}
	if !foundBranch {
		t.Fatalf("expected feat/cache-invalidation immediately after branch.create, got %+v", snap.Branches)
	}
}

func TestServeWorkspaceScanProgressiveNotifications(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var scanRes struct {
		Repos  []model.RepoSummary `json:"repos"`
		Config config.Config       `json:"config"`
	}
	client.call("workspace.scan", map[string]any{}, &scanRes)
	if len(scanRes.Repos) != 2 {
		t.Fatalf("expected 2 repos from workspace.scan, got %d", len(scanRes.Repos))
	}

	var discoveredPaths []string
	updatedPaths := make(map[string]bool)
	for len(client.notifCh) > 0 {
		n := <-client.notifCh
		switch n.Method {
		case "workspace.discovered":
			var p struct {
				Repos []struct {
					Path string `json:"Path"`
				} `json:"repos"`
			}
			if err := json.Unmarshal(n.Params, &p); err != nil {
				t.Fatalf("unmarshal workspace.discovered: %v", err)
			}
			for _, r := range p.Repos {
				discoveredPaths = append(discoveredPaths, r.Path)
			}
		case "workspace.repoUpdated":
			var p struct {
				Repo model.RepoSummary `json:"repo"`
			}
			if err := json.Unmarshal(n.Params, &p); err != nil {
				t.Fatalf("unmarshal workspace.repoUpdated: %v", err)
			}
			updatedPaths[p.Repo.Path] = true
		}
	}

	if len(discoveredPaths) != 2 {
		t.Fatalf("expected 2 repos in workspace.discovered, got %v", discoveredPaths)
	}
	if !updatedPaths[w.dirty] || !updatedPaths[w.clean] {
		t.Fatalf("expected workspace.repoUpdated for %q and %q, got %v", w.dirty, w.clean, updatedPaths)
	}
}

func TestServeRemotePeerPairAndHostScopedRPCs(t *testing.T) {
	// Local workspace
	localWS := newTestWorkspace(t)
	// Remote workspace served by a loopback PeerHost
	remoteWS := newTestWorkspace(t)
	remoteCfg, err := config.Load(remoteWS.configPath)
	if err != nil {
		t.Fatalf("load remote config: %v", err)
	}
	remoteBus := eventbus.New()
	remoteSvc := groveapp.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvc.Close)

	// Create a distinct branch and distinct dirty file on the remote repo so we can prove host routing.
	if _, err := remoteSvc.Branch.CreateBranch(t.Context(), remoteWS.dirty, "remote-only-branch", "", true); err != nil {
		t.Fatalf("create remote branch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(remoteWS.dirty, "remote-marker.txt"), []byte("hello from remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	remoteStore, err := peer.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("open remote peer store: %v", err)
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     remoteCfg,
		Store:      remoteStore,
		Services:   remoteSvc,
		Bus:        remoteBus,
		ServerName: "Remote Peer Box",
		Version:    groveSidecarVersion,
	})
	if err != nil {
		t.Fatalf("NewPeerHost: %v", err)
	}
	t.Cleanup(func() { _ = ph.Close() })

	statuses, err := ph.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil {
		t.Fatalf("PeerHost.Start: %v", err)
	}
	if len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("expected active loopback listener, got %+v", statuses)
	}
	pw, err := ph.OpenPairingWindow(statuses[0].Address, 2*time.Minute)
	if err != nil {
		t.Fatalf("OpenPairingWindow: %v", err)
	}

	client := startTestServe(t, localWS.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	// 1. remote.listHosts initially returns only local host.
	var listRes struct {
		Hosts []HostSnapshotDTO `json:"hosts"`
	}
	client.call("remote.listHosts", map[string]any{}, &listRes)
	if len(listRes.Hosts) != 1 || !listRes.Hosts[0].IsLocal || listRes.Hosts[0].Meta.ID != groveapp.LocalHostID {
		t.Fatalf("expected single local host initially, got %+v", listRes.Hosts)
	}

	// 2. Pair peer host via remote.pairPeer.
	var pairRes struct {
		Host  HostConfigDTO     `json:"host"`
		Hosts []HostSnapshotDTO `json:"hosts"`
	}
	client.call("remote.pairPeer", map[string]any{
		"inviteUri":   pw.InviteURI,
		"displayName": "Workstation",
	}, &pairRes)
	if pairRes.Host.ID == "" || pairRes.Host.Kind != config.HostKindPeer {
		t.Fatalf("unexpected paired host: %+v", pairRes.Host)
	}
	remoteHostID := pairRes.Host.ID

	// Wait until remote host becomes online.
	deadline := time.Now().Add(8 * time.Second)
	online := false
	for time.Now().Before(deadline) {
		listRes.Hosts = nil
		client.call("remote.listHosts", map[string]any{}, &listRes)
		for _, h := range listRes.Hosts {
			if h.Meta.ID == remoteHostID && h.Status == string(groveapp.HostOnline) {
				online = true
				break
			}
		}
		if online {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !online {
		t.Fatalf("timed out waiting for paired remote host %q to connect; last hosts=%+v", remoteHostID, listRes.Hosts)
	}

	// 3. remote.refreshHost discovers remote repos.
	var refreshRes struct {
		Repos []model.RepoSummary `json:"repos"`
		Host  HostSnapshotDTO     `json:"host"`
	}
	client.call("remote.refreshHost", map[string]any{"hostId": remoteHostID}, &refreshRes)
	if len(refreshRes.Repos) != 2 {
		t.Fatalf("expected 2 remote repos from remote.refreshHost, got %d", len(refreshRes.Repos))
	}

	// 4. hostId-scoped repo.loadSnapshot / diff.listChanges / branch.list / diff.getContent.
	var snapRes struct {
		Branches []model.BranchInfo `json:"Branches"`
		Changes  []model.FileChange `json:"Changes"`
	}
	client.call("repo.loadSnapshot", map[string]any{
		"hostId":   remoteHostID,
		"repoPath": remoteWS.dirty,
	}, &snapRes)
	hasRemoteBranch := false
	for _, b := range snapRes.Branches {
		if b.Name == "remote-only-branch" && b.IsCurrent {
			hasRemoteBranch = true
			break
		}
	}
	if !hasRemoteBranch {
		t.Fatalf("expected remote-only-branch in remote snapshot, got %+v", snapRes.Branches)
	}

	var changesRes struct {
		Changes []model.FileChange `json:"changes"`
	}
	client.call("diff.listChanges", map[string]any{
		"hostId":   remoteHostID,
		"repoPath": remoteWS.dirty,
	}, &changesRes)
	foundMarker := false
	for _, ch := range changesRes.Changes {
		if ch.Path == "remote-marker.txt" {
			foundMarker = true
			break
		}
	}
	if !foundMarker {
		t.Fatalf("expected remote-marker.txt in remote diff.listChanges, got %+v", changesRes.Changes)
	}

	var branchRes struct {
		Branches []model.BranchInfo `json:"branches"`
	}
	client.call("branch.list", map[string]any{
		"hostId":   remoteHostID,
		"repoPath": remoteWS.dirty,
	}, &branchRes)
	foundBranchList := false
	for _, b := range branchRes.Branches {
		if b.Name == "remote-only-branch" {
			foundBranchList = true
			break
		}
	}
	if !foundBranchList {
		t.Fatalf("expected remote-only-branch in remote branch.list, got %+v", branchRes.Branches)
	}

	var contentRes struct {
		Content  string `json:"content"`
		IsBinary bool   `json:"isBinary"`
	}
	client.call("diff.getContent", map[string]any{
		"hostId":   remoteHostID,
		"repoPath": remoteWS.dirty,
		"filePath": "remote-marker.txt",
		"ref":      "WORKTREE",
	}, &contentRes)
	if contentRes.IsBinary || !strings.Contains(contentRes.Content, "hello from remote") {
		t.Fatalf("expected remote diff.getContent to return remote-marker.txt contents, got %+v", contentRes)
	}

	// 5. Identical-path cache isolation across hosts.
	const sharedPath = "/same/path/repo"
	localKey := groveapp.RepoKey{HostID: groveapp.LocalHostID, Path: sharedPath}
	remoteKey := groveapp.RepoKey{HostID: remoteHostID, Path: sharedPath}
	client.srv.cacheMu.Lock()
	client.srv.repoCache.TouchOrCreateKey(localKey, localKey).Branches = []model.BranchInfo{{Name: "local-branch"}}
	client.srv.repoCache.TouchOrCreateKey(remoteKey, remoteKey).Branches = []model.BranchInfo{{Name: "remote-branch"}}
	client.srv.cacheMu.Unlock()

	client.srv.invalidateHostRepoCaches(remoteHostID, sharedPath)
	client.srv.cacheMu.Lock()
	localEntry, localOK := client.srv.repoCache.GetKey(localKey, groveapp.RepoKey{})
	_, remoteOK := client.srv.repoCache.GetKey(remoteKey, groveapp.RepoKey{})
	client.srv.cacheMu.Unlock()
	if !localOK || len(localEntry.Branches) != 1 || localEntry.Branches[0].Name != "local-branch" {
		t.Fatalf("expected local cache entry to remain intact after remote invalidation, got ok=%v entry=%+v", localOK, localEntry)
	}
	if remoteOK {
		t.Fatal("expected remote cache entry to be invalidated")
	}

	// 6. Disconnect and remove remote host cleanly.
	client.call("remote.disconnectHost", map[string]any{"hostId": remoteHostID}, nil)
	client.call("remote.removeHost", map[string]any{"hostId": remoteHostID}, &listRes)
	if len(listRes.Hosts) != 1 {
		t.Fatalf("expected only local host after removeHost, got %+v", listRes.Hosts)
	}
}

func TestServeSSHConsentPromptRoundTrip(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})
	prompter := &serveSSHConsentPrompter{srv: client.srv}

	// 1. Upload consent: allowed.
	uploadDone := make(chan bool, 1)
	go func() {
		ok, err := prompter.ConfirmUpload(t.Context(), ssh.UploadConsentRequest{
			HostID:      "linux-01",
			HostName:    "Linux Build",
			SSHTarget:   "dev@build-01",
			Arch:        "amd64",
			NewVersion:  "0.5.0",
			Destination: "~/.grove/bin/grove-v0.5.0",
		})
		if err != nil {
			t.Errorf("ConfirmUpload error: %v", err)
		}
		uploadDone <- ok
	}()
	select {
	case req := <-client.serverReqCh:
		if req.Method != "ssh.consentPrompt" {
			t.Fatalf("expected ssh.consentPrompt, got %q", req.Method)
		}
		var p struct {
			Kind   string `json:"kind"`
			HostID string `json:"hostId"`
			Arch   string `json:"arch"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			t.Fatal(err)
		}
		if p.Kind != "upload" || p.HostID != "linux-01" || p.Arch != "amd64" {
			t.Fatalf("unexpected upload consent params: %+v", p)
		}
		client.sendClientResponse(req.ID, map[string]any{"allowed": true}, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upload ssh.consentPrompt")
	}
	if !<-uploadDone {
		t.Fatal("expected upload consent to be allowed")
	}

	// 2. Start consent with remember=true.
	startDone := make(chan ssh.StartConsentDecision, 1)
	go func() {
		dec, err := prompter.ConfirmStart(t.Context(), ssh.StartConsentRequest{
			HostID:    "linux-01",
			HostName:  "Linux Build",
			SSHTarget: "dev@build-01",
			Command:   "~/.grove/bin/grove-v0.5.0 remote-serve --stdio",
		})
		if err != nil {
			t.Errorf("ConfirmStart error: %v", err)
		}
		startDone <- dec
	}()
	select {
	case req := <-client.serverReqCh:
		client.sendClientResponse(req.ID, map[string]any{"allowed": true, "remember": true}, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for start ssh.consentPrompt")
	}
	dec := <-startDone
	if !dec.Allowed || !dec.Remember {
		t.Fatalf("expected allowed+remember start decision, got %+v", dec)
	}

	// 3. Upgrade consent fail-closed on invalid/unknown decision.
	upgradeDone := make(chan ssh.UpgradeDecision, 1)
	go func() {
		d, err := prompter.ConfirmUpgrade(t.Context(), ssh.UpgradeConsentRequest{
			HostID:     "linux-01",
			HostName:   "Linux Build",
			OldVersion: "0.4.0",
			NewVersion: "0.5.0",
		})
		if err != nil {
			t.Errorf("ConfirmUpgrade error: %v", err)
		}
		upgradeDone <- d
	}()
	select {
	case req := <-client.serverReqCh:
		client.sendClientResponse(req.ID, map[string]any{"decision": "unknown_value"}, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upgrade ssh.consentPrompt")
	}
	if d := <-upgradeDone; d != ssh.UpgradeDecisionCancel {
		t.Fatalf("expected fail-closed cancel decision, got %q", d)
	}
}

func TestServeSidebarDeclutterAndConfigPreservation(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	// Initial scan returns both local repos + default repoSort=group.
	var scanRes struct {
		Repos         []model.RepoSummary `json:"repos"`
		RepoSort      string              `json:"repoSort"`
		PinnedRepos   []string            `json:"pinnedRepos"`
		HiddenEntries []HiddenEntryDTO    `json:"hiddenEntries"`
	}
	client.call("workspace.scan", map[string]any{}, &scanRes)
	if len(scanRes.Repos) != 2 || scanRes.RepoSort != config.RepoSortGroup {
		t.Fatalf("unexpected initial scan: repos=%d sort=%q", len(scanRes.Repos), scanRes.RepoSort)
	}

	// Capture stale config snapshot before sidebar mutations to test config.save preservation later.
	var staleCfgRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.get", map[string]any{}, &staleCfgRes)

	// 1. workspace.setRepoSort toggles to active and rejects invalid mode.
	badSort := client.callRaw("workspace.setRepoSort", map[string]any{"mode": "invalid"})
	if badSort.Error == nil {
		t.Fatal("expected invalidParams error for invalid repoSort mode")
	}
	var sortRes struct {
		RepoSort string `json:"repoSort"`
	}
	client.call("workspace.setRepoSort", map[string]any{"mode": "active"}, &sortRes)
	if sortRes.RepoSort != config.RepoSortActive {
		t.Fatalf("expected repoSort=active, got %q", sortRes.RepoSort)
	}

	// 2. workspace.togglePinRepo pins and unpins a local repo.
	var pinRes struct {
		Pinned      bool     `json:"pinned"`
		PinnedRepos []string `json:"pinnedRepos"`
	}
	client.call("workspace.togglePinRepo", map[string]any{"repoPath": w.dirty}, &pinRes)
	if !pinRes.Pinned || !slices.Contains(pinRes.PinnedRepos, w.dirty) {
		t.Fatalf("expected dirty repo pinned, got %+v", pinRes)
	}

	// 3. workspace.hideRepo hides w.clean from workspace.scan, remote.listHosts, and batchFetch.
	var hideRes struct {
		HiddenEntries []HiddenEntryDTO `json:"hiddenEntries"`
	}
	client.call("workspace.hideRepo", map[string]any{"repoPath": w.clean}, &hideRes)
	if len(hideRes.HiddenEntries) != 1 || hideRes.HiddenEntries[0].Value != w.clean || hideRes.HiddenEntries[0].IsDir {
		t.Fatalf("unexpected hiddenEntries after hideRepo: %+v", hideRes.HiddenEntries)
	}

	scanRes = struct {
		Repos         []model.RepoSummary `json:"repos"`
		RepoSort      string              `json:"repoSort"`
		PinnedRepos   []string            `json:"pinnedRepos"`
		HiddenEntries []HiddenEntryDTO    `json:"hiddenEntries"`
	}{}
	client.call("workspace.scan", map[string]any{}, &scanRes)
	if len(scanRes.Repos) != 1 || scanRes.Repos[0].Path != w.dirty {
		t.Fatalf("expected only dirty repo visible after hideRepo, got %+v", scanRes.Repos)
	}
	if scanRes.RepoSort != config.RepoSortActive || len(scanRes.PinnedRepos) != 1 || len(scanRes.HiddenEntries) != 1 {
		t.Fatalf("expected sidebar metadata in workspace.scan, got sort=%q pinned=%v hidden=%+v", scanRes.RepoSort, scanRes.PinnedRepos, scanRes.HiddenEntries)
	}

	var listHostsRes struct {
		Hosts         []HostSnapshotDTO `json:"hosts"`
		RepoSort      string            `json:"repoSort"`
		HiddenEntries []HiddenEntryDTO  `json:"hiddenEntries"`
	}
	client.call("remote.listHosts", map[string]any{}, &listHostsRes)
	if len(listHostsRes.Hosts) != 1 || len(listHostsRes.Hosts[0].Repos) != 1 || listHostsRes.Hosts[0].Repos[0].Path != w.dirty {
		t.Fatalf("expected filtered local repos in remote.listHosts, got %+v", listHostsRes.Hosts)
	}
	if len(listHostsRes.Hosts[0].PinnedRepos) != 1 || len(listHostsRes.Hosts[0].HiddenEntries) != 1 {
		t.Fatalf("expected pinnedRepos and hiddenEntries on local HostSnapshotDTO, got %+v", listHostsRes.Hosts[0])
	}

	// 4. workspace.hideDir hides the remaining group; batchFetch scoped to local must skip all hidden repos cleanly.
	dirtyGroup := scanRes.Repos[0].Group
	client.call("workspace.hideDir", map[string]any{"dirOrGroup": dirtyGroup}, &hideRes)
	var batchRes struct {
		Result model.BatchResult `json:"result"`
	}
	client.call("workspace.batchFetch", map[string]any{"hostScope": "local"}, &batchRes)
	if len(batchRes.Result.Items) != 0 {
		t.Fatalf("expected batchFetch to skip all hidden repos without falling through, got %+v", batchRes.Result)
	}

	// 5. config.save from stale snapshot must preserve sidebar-owned sort, pinned, and hidden fields.
	staleCfgRes.Config.MaxScanDepth = 6
	var saveCfgRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.save", map[string]any{"config": staleCfgRes.Config}, &saveCfgRes)
	if saveCfgRes.Config.MaxScanDepth != 6 {
		t.Fatalf("expected MaxScanDepth=6 persisted, got %d", saveCfgRes.Config.MaxScanDepth)
	}
	if saveCfgRes.Config.UI.RepoSort != config.RepoSortActive {
		t.Fatalf("config.save clobbered UI.RepoSort: got %q", saveCfgRes.Config.UI.RepoSort)
	}
	if !slices.Contains(saveCfgRes.Config.Groups.PinnedRepos, w.dirty) {
		t.Fatalf("config.save clobbered PinnedRepos: %+v", saveCfgRes.Config.Groups.PinnedRepos)
	}
	if !slices.Contains(saveCfgRes.Config.Groups.HiddenRepos, w.clean) || !slices.Contains(saveCfgRes.Config.Groups.HiddenDirs, dirtyGroup) {
		t.Fatalf("config.save clobbered hidden entries: repos=%v dirs=%v", saveCfgRes.Config.Groups.HiddenRepos, saveCfgRes.Config.Groups.HiddenDirs)
	}

	// 6. workspace.unhideEntry restores both hidden group and repo; persisted to disk.
	var unhideRes struct {
		Removed       bool             `json:"removed"`
		HiddenEntries []HiddenEntryDTO `json:"hiddenEntries"`
	}
	client.call("workspace.unhideEntry", map[string]any{"hostId": "local", "value": dirtyGroup, "isDir": true}, &unhideRes)
	if !unhideRes.Removed {
		t.Fatal("expected unhideEntry to remove hidden dir")
	}
	client.call("workspace.unhideEntry", map[string]any{"hostId": "local", "value": w.clean, "isDir": false}, &unhideRes)
	if !unhideRes.Removed || len(unhideRes.HiddenEntries) != 0 {
		t.Fatalf("expected all hidden entries cleared, got %+v", unhideRes)
	}

	client.call("workspace.scan", map[string]any{}, &scanRes)
	if len(scanRes.Repos) != 2 {
		t.Fatalf("expected both repos visible again after unhide, got %d", len(scanRes.Repos))
	}

	// Unpin restores empty pinned list and survives config reload.
	client.call("workspace.togglePinRepo", map[string]any{"repoPath": w.dirty}, &pinRes)
	if pinRes.Pinned || len(pinRes.PinnedRepos) != 0 {
		t.Fatalf("expected dirty repo unpinned, got %+v", pinRes)
	}
	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml: %v", err)
	}
	if reloaded.UI.RepoSort != config.RepoSortActive || len(reloaded.Groups.HiddenRepos) != 0 || len(reloaded.Groups.HiddenDirs) != 0 || len(reloaded.Groups.PinnedRepos) != 0 {
		t.Fatalf("unexpected reloaded config.toml state: %+v", reloaded)
	}
}

func TestServeRemoteMultiRootsPeerAndSSH(t *testing.T) {
	localWS := newTestWorkspace(t)
	remoteWS := newTestWorkspace(t)
	remoteCfg, err := config.Load(remoteWS.configPath)
	if err != nil {
		t.Fatalf("load remote config: %v", err)
	}
	remoteBus := eventbus.New()
	remoteSvc := groveapp.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvc.Close)

	remoteStore, err := peer.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("open remote peer store: %v", err)
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     remoteCfg,
		Store:      remoteStore,
		Services:   remoteSvc,
		Bus:        remoteBus,
		ServerName: "MultiRoot Peer",
		Version:    groveSidecarVersion,
	})
	if err != nil {
		t.Fatalf("NewPeerHost: %v", err)
	}
	t.Cleanup(func() { _ = ph.Close() })

	statuses, err := ph.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: statuses=%+v err=%v", statuses, err)
	}
	pw, err := ph.OpenPairingWindow(statuses[0].Address, 2*time.Minute)
	if err != nil {
		t.Fatalf("OpenPairingWindow: %v", err)
	}

	client := startTestServe(t, localWS.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	// 1. Pair Peer with scoped subset root (only w.dirty parent / repo subdir).
	var pairRes struct {
		Host  HostConfigDTO     `json:"host"`
		Hosts []HostSnapshotDTO `json:"hosts"`
	}
	client.call("remote.pairPeer", map[string]any{
		"inviteUri":   pw.InviteURI,
		"displayName": "Peer Subset",
		"roots":       []string{remoteWS.dirty},
	}, &pairRes)
	peerID := pairRes.Host.ID
	if !slices.Equal(pairRes.Host.Roots, []string{remoteWS.dirty}) {
		t.Fatalf("expected pairPeer to persist roots=%v, got %v", []string{remoteWS.dirty}, pairRes.Host.Roots)
	}

	// Wait until Peer connects and verify only scoped root repo is discovered.
	deadline := time.Now().Add(8 * time.Second)
	var listRes struct {
		Hosts []HostSnapshotDTO `json:"hosts"`
	}
	online := false
	for time.Now().Before(deadline) {
		listRes.Hosts = nil
		client.call("remote.listHosts", map[string]any{}, &listRes)
		for _, h := range listRes.Hosts {
			if h.Meta.ID == peerID && h.Status == string(groveapp.HostOnline) {
				online = true
				break
			}
		}
		if online {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !online {
		t.Fatalf("timed out waiting for scoped peer %q online; hosts=%+v", peerID, listRes.Hosts)
	}

	var refreshRes struct {
		Repos []model.RepoSummary `json:"repos"`
	}
	client.call("remote.refreshHost", map[string]any{"hostId": peerID}, &refreshRes)
	if len(refreshRes.Repos) != 1 || refreshRes.Repos[0].Path != remoteWS.dirty {
		t.Fatalf("expected Peer session scoped to %q only, got %+v", remoteWS.dirty, refreshRes.Repos)
	}

	// 2. Pin & hide entries on the Peer host, then edit Peer name & unnormalized multi-directory roots via remote.saveHost.
	client.call("workspace.togglePinRepo", map[string]any{"hostId": peerID, "repoPath": remoteWS.dirty}, nil)
	client.call("workspace.hideRepo", map[string]any{"hostId": peerID, "repoPath": remoteWS.clean}, nil)
	client.call("workspace.hideDir", map[string]any{"hostId": peerID, "dirOrGroup": "archive"}, nil)

	unnormalizedPeerRoots := []string{"~/work/games", `D:\work\client`, "/srv/repos"}
	var saveHostRes struct {
		Host HostConfigDTO `json:"host"`
	}
	client.call("remote.saveHost", map[string]any{
		"host": map[string]any{
			"id":    peerID,
			"kind":  "peer",
			"name":  "Peer Renamed",
			"roots": unnormalizedPeerRoots,
		},
	}, &saveHostRes)
	if saveHostRes.Host.Name != "Peer Renamed" {
		t.Fatalf("expected Peer name updated, got %q", saveHostRes.Host.Name)
	}
	if !slices.Equal(saveHostRes.Host.Roots, unnormalizedPeerRoots) {
		t.Fatalf("expected unnormalized Peer roots verbatim %v, got %v", unnormalizedPeerRoots, saveHostRes.Host.Roots)
	}
	if saveHostRes.Host.Address == "" || saveHostRes.Host.CertFingerprint == "" || !saveHostRes.Host.Enabled {
		t.Fatalf("expected Peer address/fingerprint/enabled preserved on partial edit, got %+v", saveHostRes.Host)
	}
	if !slices.Contains(saveHostRes.Host.PinnedRepos, remoteWS.dirty) ||
		!slices.Contains(saveHostRes.Host.HiddenRepos, remoteWS.clean) ||
		!slices.Contains(saveHostRes.Host.HiddenDirs, "archive") {
		t.Fatalf("expected Peer sidebar-owned fields preserved on remote.saveHost, got %+v", saveHostRes.Host)
	}

	// 3. Create & edit SSH host with unnormalized multi-directory roots while preserving sidebar-owned fields.
	sshRootsV1 := []string{"~/src", "/var/repos"}
	client.call("remote.saveHost", map[string]any{
		"host": map[string]any{
			"name":      "Linux Box",
			"kind":      "ssh",
			"enabled":   false,
			"sshTarget": "dev@linux-box",
			"roots":     sshRootsV1,
		},
	}, &saveHostRes)
	sshID := saveHostRes.Host.ID
	if !slices.Equal(saveHostRes.Host.Roots, sshRootsV1) {
		t.Fatalf("expected unnormalized SSH roots %v, got %v", sshRootsV1, saveHostRes.Host.Roots)
	}
	client.call("workspace.togglePinRepo", map[string]any{"hostId": sshID, "repoPath": "/var/repos/app"}, nil)
	client.call("workspace.hideRepo", map[string]any{"hostId": sshID, "repoPath": "/var/repos/legacy"}, nil)

	sshRootsV2 := []string{"~/src", "/opt/code", `C:\win\mirror`}
	client.call("remote.saveHost", map[string]any{
		"host": map[string]any{
			"id":        sshID,
			"name":      "Linux Box v2",
			"kind":      "ssh",
			"enabled":   false,
			"sshTarget": "dev@linux-box",
			"roots":     sshRootsV2,
		},
	}, &saveHostRes)
	if !slices.Equal(saveHostRes.Host.Roots, sshRootsV2) {
		t.Fatalf("expected updated SSH roots verbatim %v, got %v", sshRootsV2, saveHostRes.Host.Roots)
	}
	if !slices.Contains(saveHostRes.Host.PinnedRepos, "/var/repos/app") || !slices.Contains(saveHostRes.Host.HiddenRepos, "/var/repos/legacy") {
		t.Fatalf("expected SSH sidebar-owned fields preserved on remote.saveHost, got %+v", saveHostRes.Host)
	}
}

func TestServeConfigSaveGitOnly(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	client.call("workspace.setRepoSort", map[string]any{"mode": "active"}, nil)
	client.call("workspace.togglePinRepo", map[string]any{"repoPath": w.dirty}, nil)
	client.call("remote.saveHost", map[string]any{
		"host": map[string]any{
			"name":      "Keep Me",
			"kind":      "ssh",
			"enabled":   false,
			"sshTarget": "dev@keep-me",
			"roots":     []string{"/srv/keep"},
		},
	}, nil)

	var beforeRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.get", map[string]any{}, &beforeRes)
	beforeRes.Config.MaxScanDepth = 7
	client.call("config.save", map[string]any{"config": beforeRes.Config}, nil)

	var afterRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.save", map[string]any{
		"gitOnly": true,
		"config": config.Config{
			Roots:        []string{},
			Hosts:        []config.HostConfig{},
			MaxScanDepth: 1,
			Git: config.GitConfig{
				Source:     config.GitSourceCustom,
				GitPath:    "/opt/custom/bin/git",
				SSHKeyPath: "/home/dev/.ssh/id_ed25519",
			},
		},
	}, &afterRes)

	if afterRes.Config.Git.Source != config.GitSourceCustom || afterRes.Config.Git.GitPath != "/opt/custom/bin/git" {
		t.Fatalf("expected Git updated, got %+v", afterRes.Config.Git)
	}
	if !slices.Equal(afterRes.Config.Roots, beforeRes.Config.Roots) {
		t.Fatalf("gitOnly clobbered Roots: got %v want %v", afterRes.Config.Roots, beforeRes.Config.Roots)
	}
	if len(afterRes.Config.Hosts) != 1 || afterRes.Config.Hosts[0].SSHTarget != "dev@keep-me" {
		t.Fatalf("gitOnly clobbered Hosts: %+v", afterRes.Config.Hosts)
	}
	if afterRes.Config.MaxScanDepth != 7 || afterRes.Config.UI.RepoSort != config.RepoSortActive {
		t.Fatalf("gitOnly clobbered MaxScanDepth/UI: depth=%d sort=%q", afterRes.Config.MaxScanDepth, afterRes.Config.UI.RepoSort)
	}
	if !slices.Contains(afterRes.Config.Groups.PinnedRepos, w.dirty) {
		t.Fatalf("gitOnly clobbered PinnedRepos: %+v", afterRes.Config.Groups.PinnedRepos)
	}

	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml: %v", err)
	}
	if reloaded.Git.Source != config.GitSourceCustom || reloaded.Git.GitPath != "/opt/custom/bin/git" || len(reloaded.Hosts) != 1 || reloaded.MaxScanDepth != 7 {
		t.Fatalf("unexpected persisted config after gitOnly save: %+v", reloaded)
	}

	// Custom source with empty GitPath must still be rejected.
	bad := client.callRaw("config.save", map[string]any{
		"gitOnly": true,
		"config":  config.Config{Git: config.GitConfig{Source: config.GitSourceCustom}},
	})
	if bad.Error == nil {
		t.Fatal("expected error for custom git source with empty git_path")
	}
}

func TestServeConfigSetFileTreeModeAndPreservation(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var staleCfgRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.get", map[string]any{}, &staleCfgRes)
	if !staleCfgRes.Config.UI.FileTreeMode {
		t.Fatal("expected default UI.FileTreeMode=true")
	}

	bad := client.callRaw("config.setFileTreeMode", map[string]any{})
	if bad.Error == nil || bad.Error.Code != rpcCodeInvalidParams {
		t.Fatalf("expected invalidParams error when enabled is omitted, got %+v", bad.Error)
	}

	var setRes struct {
		FileTreeMode bool          `json:"fileTreeMode"`
		Config       config.Config `json:"config"`
	}
	client.call("config.setFileTreeMode", map[string]any{"enabled": false}, &setRes)
	if setRes.FileTreeMode || setRes.Config.UI.FileTreeMode {
		t.Fatalf("expected fileTreeMode=false in response, got %+v", setRes)
	}
	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml: %v", err)
	}
	if reloaded.UI.FileTreeMode {
		t.Fatal("expected file_tree_mode=false persisted to config.toml")
	}

	// Stale full config.save must preserve UI.FileTreeMode=false while updating other fields.
	staleCfgRes.Config.MaxScanDepth = 6
	var saveRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.save", map[string]any{"config": staleCfgRes.Config}, &saveRes)
	if saveRes.Config.MaxScanDepth != 6 || saveRes.Config.UI.FileTreeMode {
		t.Fatalf("stale config.save unexpected result: depth=%d fileTreeMode=%v", saveRes.Config.MaxScanDepth, saveRes.Config.UI.FileTreeMode)
	}

	// gitOnly config.save must also preserve UI.FileTreeMode=false.
	client.call("config.save", map[string]any{
		"gitOnly": true,
		"config": config.Config{
			UI:  config.UIConfig{FileTreeMode: true},
			Git: config.GitConfig{Source: config.GitSourceSystem},
		},
	}, &saveRes)
	if saveRes.Config.Git.Source != config.GitSourceSystem || saveRes.Config.UI.FileTreeMode {
		t.Fatalf("gitOnly config.save unexpected result: git=%+v fileTreeMode=%v", saveRes.Config.Git, saveRes.Config.UI.FileTreeMode)
	}
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml after saves: %v", err)
	}
	if reloaded.UI.FileTreeMode {
		t.Fatal("expected file_tree_mode=false preserved on disk after config.save")
	}

	client.call("config.setFileTreeMode", map[string]any{"enabled": true}, &setRes)
	if !setRes.FileTreeMode || !setRes.Config.UI.FileTreeMode {
		t.Fatalf("expected fileTreeMode=true in response, got %+v", setRes)
	}
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatalf("reload config.toml after re-enable: %v", err)
	}
	if !reloaded.UI.FileTreeMode {
		t.Fatal("expected file_tree_mode=true persisted to config.toml")
	}
}

func TestServeOnboardingStateAndSetRoots(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "fresh", "config.toml")
	client := startTestServe(t, cfgPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var initRes struct {
		ConfigPath      string `json:"configPath"`
		ConfigExists    bool   `json:"configExists"`
		NeedsOnboarding bool   `json:"needsOnboarding"`
	}
	client.call("initialize", map[string]any{}, &initRes)
	if initRes.ConfigPath != cfgPath || initRes.ConfigExists || !initRes.NeedsOnboarding {
		t.Fatalf("fresh initialize = %+v, want configExists=false needsOnboarding=true", initRes)
	}

	rootA := t.TempDir()
	rootB := t.TempDir()
	rootC := t.TempDir()
	var setRes struct {
		Config          config.Config `json:"config"`
		Roots           []string      `json:"roots"`
		NeedsOnboarding bool          `json:"needsOnboarding"`
	}
	client.call("workspace.setRoots", map[string]any{"roots": []string{rootA, rootB, rootA}}, &setRes)
	if setRes.NeedsOnboarding || !slices.Equal(setRes.Config.Roots, []string{rootA, rootB}) || !slices.Equal(setRes.Roots, []string{rootA, rootB}) {
		t.Fatalf("workspace.setRoots = %+v", setRes)
	}

	// Delta add/remove merges atomically against current server roots without overwriting concurrent entries.
	client.call("workspace.setRoots", map[string]any{"add": []string{rootC, rootA}}, &setRes)
	if !slices.Equal(setRes.Roots, []string{rootA, rootB, rootC}) {
		t.Fatalf("delta add workspace.setRoots = %+v, want [A B C]", setRes.Roots)
	}
	client.call("workspace.setRoots", map[string]any{"remove": []string{rootB}}, &setRes)
	if !slices.Equal(setRes.Roots, []string{rootA, rootC}) {
		t.Fatalf("delta remove workspace.setRoots = %+v, want [A C]", setRes.Roots)
	}

	// Clearing roots returns needsOnboarding=true when no remote hosts exist.
	client.call("workspace.setRoots", map[string]any{"roots": []string{}}, &setRes)
	if !setRes.NeedsOnboarding || len(setRes.Config.Roots) != 0 {
		t.Fatalf("empty workspace.setRoots = %+v, want needsOnboarding=true", setRes)
	}

	// Adding a remote host satisfies onboarding even with empty local roots.
	client.call("remote.saveHost", map[string]any{
		"host": map[string]any{
			"name":      "Linux Box",
			"kind":      "ssh",
			"enabled":   false,
			"sshTarget": "dev@linux-box",
		},
	}, nil)
	var cfgRes struct {
		ConfigExists    bool `json:"configExists"`
		NeedsOnboarding bool `json:"needsOnboarding"`
	}
	client.call("config.get", map[string]any{}, &cfgRes)
	if !cfgRes.ConfigExists || cfgRes.NeedsOnboarding {
		t.Fatalf("remote-only config.get = %+v, want configExists=true needsOnboarding=false", cfgRes)
	}
}

func TestServeBranchResolveConflictRejectsDriftedExpectedState(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(1)
	t.Cleanup(runner.Close)
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "f.txt")
	git("commit", "-m", "base")
	// Construct an AU index state (stage 2 present, stage 3 absent).
	oursOID := git("rev-parse", "HEAD:f.txt")
	git("update-index", "--force-remove", "--", "f.txt")
	if _, err := runner.RunWithStdin(t.Context(), repo, []byte(fmt.Sprintf("100644 %s 2\tf.txt\n", oursOID)), "update-index", "--index-info"); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	client := startTestServe(t, cfgPath, nil)

	// Stale caller thinks file is UU and asks for theirs -> MUST be rejected without deleting f.txt!
	resp := client.callRaw("branch.resolveConflict", map[string]any{
		"repoPath":     repo,
		"path":         "f.txt",
		"resolution":   "theirs",
		"expectedCode": "UU",
	})
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "conflict state changed") {
		t.Fatalf("expected drift error for UU->AU, got %+v", resp.Error)
	}
	if _, err := os.Stat(filepath.Join(repo, "f.txt")); err != nil {
		t.Fatalf("rejected drifted resolveConflict must not delete f.txt: %v", err)
	}

	// Live Marker Re-Check: UU conflict with markers on disk -> requireCleanMarkers: true MUST reject
	// without staging, while requireCleanMarkers: false (explicit Stage Anyway) MUST succeed!
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("<<<<<<< HEAD\na\n=======\nb\n>>>>>>> topic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunWithStdin(t.Context(), repo, []byte(fmt.Sprintf("100644 %s 1\tf.txt\n100644 %s 2\tf.txt\n100644 %s 3\tf.txt\n", oursOID, oursOID, oursOID)), "update-index", "--index-info"); err != nil {
		t.Fatal(err)
	}
	respMarkers := client.callRaw("branch.resolveConflict", map[string]any{
		"repoPath":            repo,
		"path":                "f.txt",
		"resolution":          "resolved",
		"expectedCode":        "UU",
		"requireCleanMarkers": true,
	})
	if respMarkers.Error == nil || !strings.Contains(respMarkers.Error.Message, "conflict markers detected") {
		t.Fatalf("expected conflict markers rejection with requireCleanMarkers=true, got %+v", respMarkers.Error)
	}
	if unmerged := git("ls-files", "--unmerged", "--", "f.txt"); unmerged == "" {
		t.Fatal("rejected requireCleanMarkers=true still staged f.txt")
	}

	// Explicit Stage Anyway (requireCleanMarkers: false/omitted) succeeds cleanly.
	var okRes struct {
		OK bool `json:"ok"`
	}
	client.call("branch.resolveConflict", map[string]any{
		"repoPath":            repo,
		"path":                "f.txt",
		"resolution":          "resolved",
		"expectedCode":        "UU",
		"requireCleanMarkers": false,
	}, &okRes)
	if !okRes.OK {
		t.Fatal("expected Stage Anyway (requireCleanMarkers=false) to succeed")
	}
	if unmerged := git("ls-files", "--unmerged", "--", "f.txt"); unmerged != "" {
		t.Fatalf("expected f.txt staged after Stage Anyway, still unmerged: %q", unmerged)
	}
}

func TestServePreservesExternalDialogDefaultsOnConfigWrites(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var staleCfgRes struct {
		Config config.Config `json:"config"`
	}
	client.call("config.get", map[string]any{}, &staleCfgRes)
	if staleCfgRes.Config.UI.CreateTagPush {
		t.Fatal("expected initial CreateTagPush=false")
	}

	// Simulate Desktop GUI persisting remembered dialog defaults while grove serve is running.
	external, err := config.Load(w.configPath)
	if err != nil {
		t.Fatalf("load config.toml: %v", err)
	}
	external.UI.CreateTagPush = true
	external.UI.SaveStashIncludeUntracked = true
	external.UI.MergeStrategy = "no_ff"
	external.UI.NewBranchCheckout = false
	external.UI.CreateWorktreeNewBranch = false
	external.UI.GitFlowFinishDeleteBranch = false
	external.UI.GitFlowFinishCreateTag = false
	if err := config.Save(w.configPath, external); err != nil {
		t.Fatalf("save external config.toml: %v", err)
	}

	assertPreserved := func(step string) {
		t.Helper()
		reloaded, err := config.Load(w.configPath)
		if err != nil {
			t.Fatalf("%s: reload config.toml: %v", step, err)
		}
		if !reloaded.UI.CreateTagPush || !reloaded.UI.SaveStashIncludeUntracked ||
			reloaded.UI.MergeStrategy != "no_ff" || reloaded.UI.NewBranchCheckout ||
			reloaded.UI.CreateWorktreeNewBranch || reloaded.UI.GitFlowFinishDeleteBranch ||
			reloaded.UI.GitFlowFinishCreateTag {
			t.Fatalf("%s: clobbered GUI dialog defaults on disk: %+v", step, reloaded.UI)
		}
	}

	var freshGet struct {
		Config config.Config `json:"config"`
	}
	client.call("config.get", map[string]any{}, &freshGet)
	if !freshGet.Config.UI.CreateTagPush {
		t.Fatalf("config.get did not reflect external create_tag_push=true: %+v", freshGet.Config.UI)
	}

	client.call("config.setFileTreeMode", map[string]any{"enabled": false}, nil)
	assertPreserved("config.setFileTreeMode")

	client.call("workspace.setRepoSort", map[string]any{"mode": config.RepoSortActive}, nil)
	assertPreserved("workspace.setRepoSort")

	client.call("workspace.togglePinRepo", map[string]any{"repoPath": w.dirty}, nil)
	assertPreserved("workspace.togglePinRepo")

	staleCfgRes.Config.MaxScanDepth = 6
	client.call("config.save", map[string]any{"config": staleCfgRes.Config}, nil)
	assertPreserved("stale config.save")

	client.call("config.save", map[string]any{
		"gitOnly": true,
		"config":  config.Config{Git: config.GitConfig{Source: config.GitSourceSystem}},
	}, nil)
	assertPreserved("gitOnly config.save")
}

func TestServePushRemoteAheadReturnsDiagnosis(t *testing.T) {
	w := newTestWorkspace(t)
	runner := gitexec.NewRunner(2)
	gitIn := func(dir string, args ...string) {
		t.Helper()
		if _, err := runner.Run(t.Context(), dir, args...); err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
	}

	tmp := t.TempDir()
	remote := filepath.Join(tmp, "origin.git")
	gitIn(tmp, "init", "--bare", remote)
	gitIn(w.clean, "remote", "add", "origin", remote)
	gitIn(w.clean, "push", "-u", "origin", "main")

	other := filepath.Join(tmp, "other")
	gitIn(tmp, "clone", "-b", "main", remote, other)
	gitIn(other, "config", "user.name", "Other")
	gitIn(other, "config", "user.email", "other@example.com")
	writeFile(t, other, "remote.txt", "ahead\n")
	gitIn(other, "add", "remote.txt")
	gitIn(other, "commit", "-m", "remote ahead")
	gitIn(other, "push", "origin", "main")

	writeFile(t, w.clean, "local.txt", "local\n")
	gitIn(w.clean, "add", "local.txt")
	gitIn(w.clean, "commit", "-m", "local commit")

	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})
	ch, _ := client.sendRequestAsync(1, "diff.push", map[string]any{"repoPath": w.clean})
	resp := <-ch
	if resp.Error == nil {
		t.Fatal("expected diff.push error when remote is ahead")
	}
	rawData, err := json.Marshal(resp.Error.Data)
	if err != nil {
		t.Fatalf("marshal error.data: %v", err)
	}
	var payload struct {
		Diagnosis groveapp.GitErrorDiagnosis `json:"diagnosis"`
	}
	if err := json.Unmarshal(rawData, &payload); err != nil {
		t.Fatalf("unmarshal error.data (%s): %v", rawData, err)
	}
	if payload.Diagnosis.Kind != groveapp.GitErrorPushRemoteAhead {
		t.Fatalf("diagnosis kind = %q, want %q (payload=%+v)", payload.Diagnosis.Kind, groveapp.GitErrorPushRemoteAhead, payload.Diagnosis)
	}
	if len(payload.Diagnosis.Actions) < 2 || payload.Diagnosis.Actions[0].Kind != groveapp.ErrorActionPullRebase {
		t.Fatalf("diagnosis actions = %+v, want pull_rebase + pull_merge", payload.Diagnosis.Actions)
	}
}

func TestServeBackgroundScanAndRefresh(t *testing.T) {
	w := newTestWorkspace(t)
	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var scanRes struct {
		Repos []model.RepoSummary `json:"repos"`
	}
	client.call("workspace.scan", map[string]any{"background": true}, &scanRes)
	if len(scanRes.Repos) != 2 {
		t.Fatalf("background workspace.scan returned %d repos, want 2", len(scanRes.Repos))
	}

	var refreshRes struct {
		Repo model.RepoSummary `json:"repo"`
	}
	client.call("workspace.refreshRepo", map[string]any{"repoPath": w.dirty, "background": true}, &refreshRes)
	if refreshRes.Repo.Path != w.dirty || refreshRes.Repo.StagedCount != 1 {
		t.Fatalf("unexpected background refreshRepo: %+v", refreshRes.Repo)
	}
}

func TestServeDiffPushSupportsRemoteBranchTagsAndForceWithLease(t *testing.T) {
	w := newTestWorkspace(t)
	runner := gitexec.NewRunner(2)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
		return strings.TrimSpace(out)
	}

	remote := filepath.Join(t.TempDir(), "origin.git")
	gitIn(w.clean, "init", "--bare", remote)
	gitIn(w.clean, "remote", "add", "origin", remote)
	gitIn(w.clean, "push", "-u", "origin", "main")
	gitIn(w.clean, "branch", "topic")
	gitIn(w.clean, "tag", "v3.0.0")

	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var res struct {
		Output string `json:"output"`
	}
	client.call("diff.push", map[string]any{
		"repoPath":     w.clean,
		"remote":       "origin",
		"branch":       "topic",
		"remoteBranch": "release",
		"pushAllTags":  true,
	}, &res)
	if got := gitIn(remote, "rev-parse", "refs/heads/release"); got != gitIn(w.clean, "rev-parse", "refs/heads/topic") {
		t.Fatalf("remote release = %s, want topic HEAD", got)
	}
	if got := gitIn(remote, "rev-parse", "refs/tags/v3.0.0"); got == "" {
		t.Fatal("expected v3.0.0 tag pushed via diff.push pushAllTags")
	}
	if saved, err := config.Load(w.configPath); err != nil || !saved.UI.PushAllTags {
		t.Fatalf("config after diff.push pushAllTags=true: %+v, %v", saved, err)
	}

	// Amend main and force-with-lease push without pushAllTags param: must NOT clobber remembered PushAllTags=true.
	writeFile(t, w.clean, "serve-force.txt", "v2\n")
	gitIn(w.clean, "add", "serve-force.txt")
	gitIn(w.clean, "commit", "--amend", "--no-edit")
	client.call("diff.push", map[string]any{
		"repoPath":       w.clean,
		"remote":         "origin",
		"branch":         "main",
		"forceWithLease": true,
	}, &res)
	if got := gitIn(remote, "rev-parse", "refs/heads/main"); got != gitIn(w.clean, "rev-parse", "HEAD") {
		t.Fatalf("remote main after forceWithLease = %s, want %s", got, gitIn(w.clean, "rev-parse", "HEAD"))
	}
	if saved, err := config.Load(w.configPath); err != nil || !saved.UI.PushAllTags {
		t.Fatalf("direct diff.push without pushAllTags clobbered UI.PushAllTags: %+v, %v", saved, err)
	}

	// Explicit pushAllTags=false persists false.
	client.call("diff.push", map[string]any{
		"repoPath":    w.clean,
		"remote":      "origin",
		"branch":      "main",
		"pushAllTags": false,
	}, &res)
	if saved, err := config.Load(w.configPath); err != nil || saved.UI.PushAllTags {
		t.Fatalf("config after diff.push pushAllTags=false: %+v, %v", saved, err)
	}
}

func TestServeBranchCheckConflicts(t *testing.T) {
	w := newTestWorkspace(t)
	runner := gitexec.NewRunner(4)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}

	gitIn(w.clean, "checkout", "-b", "conflict-side")
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Version = 99\n")
	gitIn(w.clean, "add", "baseline.go")
	gitIn(w.clean, "commit", "-m", "side change")

	gitIn(w.clean, "checkout", "main")
	writeFile(t, w.clean, "baseline.go", "package baseline\n\nconst Version = 42\n")
	gitIn(w.clean, "add", "baseline.go")
	gitIn(w.clean, "commit", "-m", "main change")

	client := startTestServe(t, w.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})

	var res model.ConflictCheckResult
	client.call("branch.checkConflicts", map[string]any{
		"repoPath":  w.clean,
		"kind":      "merge",
		"sourceRef": "conflict-side",
		"targetRef": "main",
	}, &res)
	if res.Status != model.ConflictCheckConflict || !slices.Contains(res.ConflictFiles, "baseline.go") {
		t.Fatalf("branch.checkConflicts = %+v, want conflict on baseline.go", res)
	}
}
