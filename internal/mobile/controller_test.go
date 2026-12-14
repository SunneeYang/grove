package mobile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	goRuntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/runtime"
	"grove/internal/remote/server"
)

func TestMain(m *testing.M) {
	if handled, code := gitexec.RunAskPassHelper(os.Args[1:], os.Getenv, os.Stdout); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func waitState(t *testing.T, c *Controller, cond func(State) bool) State {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if s := c.Snapshot(); cond(s) {
			return s
		}
	}
	s := c.Snapshot()
	t.Fatalf("timeout: target=%v busy=%q error=%q loading=%v hosts=%d", s.Target, s.Busy, s.Error, s.Loading, len(s.Hosts))
	return State{}
}

func idle(t *testing.T, c *Controller, wantErr bool) State {
	t.Helper()
	s := waitState(t, c, func(s State) bool { return s.Busy == "" && !s.Loading && !s.LoadingDiff && !s.LoadingHistory })
	if (s.Error != "") != wantErr {
		t.Fatalf("target=%v error=%q notice=%q wantError=%v", s.Target, s.Error, s.Notice, wantErr)
	}
	return s
}

type vault map[string][]byte

func (v vault) Get(k string) ([]byte, error) {
	if v[k] == nil {
		return nil, os.ErrNotExist
	}
	return v[k], nil
}
func (v vault) Set(k string, b []byte) error { v[k] = slices.Clone(b); return nil }

func TestPeerWorkflow(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(2)
	defer runner.Close()
	git := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	put := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Grove Test")
	git("config", "user.email", "test@example.invalid")
	mid := strings.Repeat("context\n", 12)
	put("a.txt", "old\n"+mid+"old\n")
	git("add", "a.txt")
	git("commit", "-m", "base")
	bare := filepath.Join(t.TempDir(), "origin.git")
	git("init", "--bare", bare)
	git("remote", "add", "origin", bare)
	git("push", "-u", "origin", "main")
	put("a.txt", "one\n"+mid+"two\n")
	cfg := config.Default()
	cfg.Roots = []string{root}
	bus := eventbus.New()
	local := app.NewServices(cfg, bus)
	defer local.Close()
	host := runtime.NewManager(runtime.Options{Config: cfg, LocalServices: local, LocalBus: bus, AuthStoreDir: t.TempDir()})
	defer host.Close()
	host.Start(t.Context())
	if _, err := host.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	win, err := host.GeneratePairingInvite("", 0)
	if err != nil {
		t.Fatal(err)
	}
	Secrets = vault{}
	SecretNotFound = os.ErrNotExist
	defer func() { Secrets = nil; SecretNotFound = nil }()
	dir := t.TempDir()
	c, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a := c.Actions()
	a.Preview(win.InviteURI)
	inv := c.Snapshot().Invitation
	if inv == nil || inv.Address == "" || inv.Fingerprint == "" {
		t.Fatal("missing preview")
	}
	a.Pair(inv.ID+1, "wrong", nil)
	if c.Snapshot().Busy != "" {
		t.Fatal("stale pairing accepted")
	}
	a.Pair(inv.ID, "test", nil)
	online := func(s State) bool {
		return s.Busy == "" && len(s.Hosts) == 1 && s.Hosts[0].Status == app.HostOnline && len(s.Hosts[0].Repos) > 0
	}
	s := waitState(t, c, online)
	if _, err := os.Stat(filepath.Join(dir, "grove", "remote_auth", "client-key.pem")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private key on disk")
	}
	key := app.RepoKey{HostID: s.Hosts[0].Meta.ID, Path: repo}
	a.Select(key)
	s = idle(t, c, false)
	if !s.CanWrite || !s.CanPush || len(s.Changes) != 1 || s.Changes[0].UnstagedHunks != 2 {
		t.Fatalf("bad initial state %+v %v %v %v", s.Changes, s.CanWrite, s.CanPush, s.Target)
	}
	a.Stage(s.Target, "", false)
	s = idle(t, c, true)
	if git("diff", "--cached") != "" {
		t.Fatal("empty path staged")
	}
	old := s.Target
	a.ShowFile(s.Target, File{Path: "a.txt"}, Options{})
	s = idle(t, c, false)
	if s.Diff == nil || len(s.Diff.Hunks) != 2 {
		t.Fatal("missing diff")
	}
	a.StageAll(old, false)
	idle(t, c, true)
	if git("diff", "--cached") != "" {
		t.Fatal("stale selection staged")
	}
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, false)
	if len(s.Changes) != 1 || s.Changes[0].StagedHunks != 1 || s.Changes[0].UnstagedHunks != 1 {
		t.Fatal("partial stage missing")
	}
	a.ShowFile(s.Target, File{Path: "a.txt", Staged: true}, Options{})
	s = idle(t, c, false)
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, false)
	if git("diff", "--cached") != "" {
		t.Fatal("unstage hunk failed")
	}
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, false)
	index := git("show", ":a.txt")
	put("a.txt", "one\n"+mid+"xxx\n")
	a.StageAll(s.Target, false)
	s = idle(t, c, true)
	if git("show", ":a.txt") != index {
		t.Fatal("stale content staged")
	}
	a.Discard(s.Target, "a.txt")
	s = idle(t, c, false)
	if git("show", ":a.txt") != index || git("diff") != "" || git("diff", "--cached") == "" {
		t.Fatal("discard damaged index or left unstaged changes")
	}
	put("a.txt", "one\n"+mid+"two\n")
	put("b.txt", "extra\n")
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	a.StageAll(s.Target, true)
	s = idle(t, c, false)
	if git("diff", "--cached") != "" {
		t.Fatal("partial unstage all failed")
	}
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, false)
	a.StageAll(s.Target, false)
	s = idle(t, c, false)
	if git("diff", "--cached", "--name-only") != "a.txt\nb.txt" || git("diff") != "" {
		t.Fatal("partial stage all failed")
	}
	put("b.txt", "other\n")
	git("add", "b.txt")
	a.Commit(s.Target, "stale", false, false)
	s = idle(t, c, true)
	if git("log", "-1", "--format=%s") != "base" {
		t.Fatal("committed stale index")
	}
	git("switch", "-c", "other")
	a.Commit(s.Target, "wrong", false, false)
	s = idle(t, c, true)
	if subject := git("log", "-1", "--format=%s"); subject != "base" {
		t.Fatalf("committed wrong branch: %q", subject)
	}
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	if s.Target.Branch != "other" {
		t.Fatalf("branch after rejection and refresh: %v", s.Target)
	}
	git("switch", "main")
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	t0 := s.Target
	a.Commit(t0, "local", false, false)
	a.Commit(t0, "duplicate", false, false)
	s = idle(t, c, false)
	if s.Committed == nil || *s.Committed != t0 || s.Repo.Ahead != 1 || git("log", "-1", "--format=%s") != "local" {
		t.Fatal("commit only failed")
	}
	a.Commit(s.Target, "local amended", true, false)
	s = idle(t, c, false)
	if s.Repo.Ahead != 1 || git("log", "-1", "--format=%s") != "local amended" {
		t.Fatal("amend failed")
	}
	a.History(s.Target, false)
	s = idle(t, c, false)
	if len(s.Graph) != 2 || s.Graph[0].Graph == nil {
		t.Fatal("missing history")
	}
	a.Detail(s.Target, s.Graph[0].Hash)
	s = idle(t, c, false)
	if len(s.CommitFiles) != 2 {
		t.Fatal("missing files")
	}
	a.ShowFile(s.Target, File{Commit: s.Commit.Hash, Path: "a.txt"}, Options{})
	s = idle(t, c, false)
	if s.Diff == nil || s.File.Commit == "" {
		t.Fatal("missing historical diff")
	}
	a.Hunk(s.Target, s.File, 0)
	s = idle(t, c, true)
	a.DiscardHunk(s.Target, s.File, 0)
	s = idle(t, c, true)
	a.Push(s.Target)
	s = idle(t, c, false)
	if s.Repo.Ahead != 0 || git("rev-parse", "origin/main") != s.Target.Head {
		t.Fatal("push while viewing history failed")
	}
	a.Detail(s.Target, "")
	s = idle(t, c, false)
	// A temporary file remote prompts via the real Git helper and mTLS RPC.
	git("config", "remote.origin.uploadpack", `"$GIT_ASKPASS" "Password:" >/dev/null && git-upload-pack`)
	a.Fetch(s.Target)
	prompt := waitState(t, c, func(s State) bool { return s.Prompt != nil }).Prompt
	if prompt.HostID != key.HostID || prompt.Action != "Fetch" || !prompt.Secret {
		t.Fatal("prompt origin")
	}
	a.Answer(prompt.ID+1, "wrong", false)
	if c.Snapshot().Prompt == nil {
		t.Fatal("stale answer")
	}
	a.Answer(prompt.ID, "", true)
	s = idle(t, c, true)
	a.Fetch(s.Target)
	prompt = waitState(t, c, func(s State) bool { return s.Prompt != nil }).Prompt
	a.Answer(prompt.ID, "test-only", false)
	s = idle(t, c, false)
	git("config", "--unset", "remote.origin.uploadpack")
	a.PullFF(s.Target)
	s = idle(t, c, false)
	a.CreateBranch(s.Target, "topic")
	s = idle(t, c, false)
	a.Switch(s.Target, "topic")
	s = idle(t, c, false)
	if s.Target.Branch != "topic" {
		t.Fatal("switch failed")
	}
	a.Switch(s.Target, "main")
	s = idle(t, c, false)
	a.DeleteBranch(s.Target, "topic")
	s = idle(t, c, false)
	wt := filepath.Join(root, "linked")
	a.CreateWorktree(s.Target, "linked", wt, true)
	s = idle(t, c, false)
	if s.Repo.WorktreeCount != 2 {
		t.Fatalf("no worktree: %+v", s.Repo)
	}
	a.Select(app.RepoKey{HostID: key.HostID, Path: wt})
	s = idle(t, c, false)
	if s.Target.Key.Path != wt || s.Target.Branch != "linked" {
		t.Fatal("linked worktree not selected")
	}
	a.Select(key)
	s = idle(t, c, false)
	a.RemoveWorktree(s.Target, wt)
	s = idle(t, c, false)
	if s.Repo.WorktreeCount != 1 {
		t.Fatal("worktree remained")
	}
	git("remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "missing"))
	put("b.txt", "new value\n")
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	a.Stage(s.Target, "b.txt", false)
	s = idle(t, c, false)
	t1 := s.Target
	a.Commit(t1, "push rejected", false, true)
	s = idle(t, c, true)
	if s.Committed == nil || *s.Committed != t1 || s.Repo.Ahead != 1 || !strings.Contains(s.Error, "push failed") {
		t.Fatal("partial commit outcome lost")
	}
	git("switch", "-c", "conflict")
	put("b.txt", "side\n")
	git("commit", "-am", "side")
	git("switch", "main")
	put("b.txt", "main\n")
	git("commit", "-am", "main")
	for _, abort := range []bool{true, false} {
		if _, err := runner.Run(t.Context(), repo, "merge", "conflict"); err == nil {
			t.Fatal("expected conflict")
		}
		a.Refresh(key.HostID)
		s = idle(t, c, false)
		if !s.Operation.HasConflicts || s.Operation.Kind != model.OpMerge {
			t.Fatal("missing conflict")
		}
		a.Continue(s.Target)
		s = idle(t, c, true)
		if abort {
			a.Abort(s.Target)
		} else {
			put("b.txt", "resolved\n")
			git("add", "b.txt")
			a.Refresh(key.HostID)
			s = idle(t, c, false)
			a.Continue(s.Target)
		}
		s = idle(t, c, false)
		if s.Operation.InProgress || s.Operation.HasConflicts {
			t.Fatal("conflict remained")
		}
	}
	// Grow a temporary history without spawning 200 Git subprocesses.
	var commits strings.Builder
	for i := range 201 {
		fmt.Fprintf(&commits, "commit refs/heads/archive\ncommitter Test <test@example.invalid> %d +0000\ndata 1\nx\n\n", 1000000000+i)
	}
	if _, err := runner.RunWithStdin(t.Context(), repo, []byte(commits.String()), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	a.History(s.Target, false)
	s = idle(t, c, false)
	if !s.More || len(s.Graph) != 200 {
		t.Fatal("missing page boundary")
	}
	a.History(s.Target, true)
	s = idle(t, c, false)
	if s.More || len(s.Graph) <= 200 || s.Graph[200].Graph == nil {
		t.Fatal("missing next page")
	}
	// Verify media and the on-demand pixel comparison through the same RPC proxies.
	putImage := func(red uint8) {
		var raw bytes.Buffer
		img := image.NewRGBA(image.Rect(0, 0, 2, 2))
		img.Set(0, 0, color.RGBA{R: red, A: 255})
		if err := png.Encode(&raw, img); err != nil {
			t.Fatal(err)
		}
		put("img.png", raw.String())
	}
	putImage(100)
	put("data.csv", "id,name\n1,old\n")
	git("add", "img.png", "data.csv")
	git("commit", "-m", "media")
	putImage(200)
	put("data.csv", "id,name\n1,new\n")
	put("lfs.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("a", 64)+"\nsize 10\n")
	a.Refresh(key.HostID)
	s = idle(t, c, false)
	a.ShowFile(s.Target, File{Path: "img.png"}, Options{})
	s = idle(t, c, false)
	if s.Diff == nil || s.Diff.Image == nil || s.Diff.Image.DiffPNG != nil {
		t.Fatal("missing image or eager comparison")
	}
	a.ShowFile(s.Target, s.File, Options{PixelDiff: true})
	s = idle(t, c, false)
	if s.Diff.Image.ChangedPixels != 1 || len(s.Diff.Image.DiffPNG) == 0 {
		t.Fatal("pixel comparison")
	}
	a.ShowFile(s.Target, File{Path: "data.csv"}, Options{Format: "standard", Keys: []string{"id"}})
	s = idle(t, c, false)
	if table := s.Diff.Table; table == nil || len(table.Sheets) != 1 || table.Sheets[0].Modified != 1 {
		t.Fatalf("invalid table: %+v", table)
	}
	a.ShowFile(s.Target, File{Path: "lfs.bin"}, Options{})
	s = idle(t, c, false)
	if s.Presence != lfs.PresencePointer {
		t.Fatal("expected LFS pointer")
	}
	a.Discard(s.Target, "lfs.bin")
	s = idle(t, c, false)
	if _, err := os.Stat(filepath.Join(repo, "lfs.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked file was not discarded: %v", err)
	}

	a.Pin(key)
	idle(t, c, false)
	c.Pause()
	if c.Snapshot().CanWrite || c.mgr.ServicesForHost(key.HostID) != nil {
		t.Fatal("writes live in background")
	}
	a.Push(s.Target)
	c.ResumeNow()
	waitState(t, c, func(s State) bool { return online(s) && s.CanWrite })
	c.Close()
	c2, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	s = waitState(t, c2, online)
	if !s.Pinned[key] {
		t.Fatal("pin did not survive reconnect")
	}
	// A second Peer advertises exactly the same repository path.
	other := runtime.NewManager(runtime.Options{Config: cfg, LocalServices: local, LocalBus: bus, AuthStoreDir: t.TempDir()})
	defer other.Close()
	other.Start(t.Context())
	if _, err := other.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	next, err := other.GeneratePairingInvite("", 0)
	if err != nil {
		t.Fatal(err)
	}
	a = c2.Actions()
	a.Preview(next.InviteURI)
	a.Pair(c2.Snapshot().Invitation.ID, "test", nil)
	s = waitState(t, c2, func(s State) bool { return s.Busy == "" && len(s.Hosts) == 2 && len(s.Hosts[1].Repos) > 0 })
	second := app.RepoKey{HostID: s.Hosts[1].Meta.ID, Path: repo}
	if second == key || s.Pinned[second] {
		t.Fatal("host state leaked")
	}
	a.Select(key)
	s = idle(t, c2, false)
	a.ShowFile(s.Target, File{Path: "img.png"}, Options{PixelDiff: true})
	a.Select(second)
	a.StageAll(s.Target, false)
	s = idle(t, c2, true)
	if s.Target.Key != second || s.Diff != nil || git("diff", "--cached") != "" {
		t.Fatal("stale write crossed host")
	}
	a.RemoveHost(second.HostID)
	idle(t, c2, false)
	a.RemoveHost(key.HostID)
	if len(idle(t, c2, false).Hosts) != 0 {
		t.Fatal("remove failed")
	}
}

func TestStagePaths(t *testing.T) {
	ch := Change{Path: "new", Staged: &model.FileChange{Status: "R", Path: "new", OldPath: "old", Staged: true}, Unstaged: &model.FileChange{Status: "M", Path: "new"}}
	for _, tt := range []struct {
		path      string
		undo, all bool
		want      []string
	}{
		{"", false, false, nil}, {"new", true, false, []string{"new", "old"}}, {"", true, true, []string{"new", "old"}}, {"", false, true, []string{"new"}}, {"missing", true, false, nil},
	} {
		if got := stagePaths([]Change{ch}, tt.path, tt.undo, tt.all); !slices.Equal(got, tt.want) {
			t.Fatalf("paths=%v want %v", got, tt.want)
		}
	}
}

func TestRejectUnknownPrompt(t *testing.T) {
	c, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	resp, err := c.askPass(context.Background(), "fake", "test", "Push", gitexec.AskPassRequest{})
	if err != nil || !resp.Cancelled || c.Snapshot().Prompt != nil {
		t.Fatal("accepted an unsolicited prompt")
	}
}

type stubControllerRelayProvider struct {
	mu     sync.Mutex
	hosts  []rpc.RelayHostInfo
	target server.RelayTarget
}

func (p *stubControllerRelayProvider) ListRelayHosts() []rpc.RelayHostInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.hosts)
}

func (p *stubControllerRelayProvider) ResolveRelayHost(targetID string) (server.RelayTarget, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.hosts) == 0 || targetID != p.target.ID {
		return server.RelayTarget{}, rpc.ErrPermissionDenied
	}
	return p.target, nil
}

func (p *stubControllerRelayProvider) SetHosts(hosts []rpc.RelayHostInfo) {
	p.mu.Lock()
	p.hosts = slices.Clone(hosts)
	p.mu.Unlock()
}

func TestRelayedHostPinPersistenceAndRemoveGuard(t *testing.T) {
	if goRuntime.GOOS == "windows" {
		t.Skip("relayed Linux SSH fixture uses POSIX local temp git repo paths")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	// Prepare a real temp Git repo served through a PeerHost relay target so Controller
	// exercises live selection + Pin on a dynamic relayed host (not in cfg.Hosts).
	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "linux-app")
	if err := os.MkdirAll(linuxRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(2)
	defer runner.Close()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Grove Test"},
		{"config", "user.email", "test@example.invalid"},
	} {
		if _, err := runner.Run(t.Context(), linuxRepo, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(linuxRepo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), linuxRepo, "add", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), linuxRepo, "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()

	macRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	macCfg := config.Default()
	macCfg.Roots = []string{macRoot}
	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "peer-store"))
	if err != nil {
		t.Fatal(err)
	}
	relayProvider := &stubControllerRelayProvider{
		hosts: []rpc.RelayHostInfo{{
			ID:      "dev",
			Name:    "Linux Dev",
			OS:      "linux",
			PathSep: "/",
			Status:  string(app.HostOnline),
			Online:  true,
		}},
		target: server.RelayTarget{
			ID:       "dev",
			Name:     "Linux Dev",
			OS:       "linux",
			PathSep:  "/",
			Roots:    []string{linuxRoot},
			Services: linuxSvcs,
			Bus:      linuxBus,
		},
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:        macCfg,
		Store:         store,
		ServerName:    "Work Mac",
		Version:       "0.7.0",
		RelayProvider: relayProvider,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ph.Close()
	statuses, err := ph.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start PeerHost: statuses=%+v err=%v", statuses, err)
	}
	pw, err := ph.OpenPairingWindow(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	c, err := Open(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	c.Actions().Preview(pw.InviteURI)
	inv := waitState(t, c, func(s State) bool { return s.Invitation != nil }).Invitation
	c.Actions().Pair(inv.ID, "Work Mac", nil)

	var parentID, relayHostID string
	waitState(t, c, func(s State) bool {
		if s.Busy != "" {
			return false
		}
		for _, h := range s.Hosts {
			if h.Meta.RelayParentID != "" && h.Status == app.HostOnline && len(h.Repos) == 1 {
				parentID = h.Meta.RelayParentID
				relayHostID = h.Meta.ID
				return true
			}
		}
		return false
	})

	// Select the relayed repo, then Pin it: selection MUST remain on relayKey (must not clear!).
	relayKey := app.RepoKey{HostID: relayHostID, Path: linuxRepo}
	c.Actions().Select(relayKey)
	sSel := waitState(t, c, func(s State) bool {
		return s.Target.Key == relayKey && !s.Loading && s.Busy == ""
	})
	if sSel.Target.Key != relayKey {
		t.Fatalf("expected selected target %v, got %v", relayKey, sSel.Target.Key)
	}

	c.Actions().Pin(relayKey)
	s := idle(t, c, false)
	if !s.Pinned[relayKey] {
		t.Fatalf("expected relayed repo %v to be pinned, got %+v", relayKey, s.Pinned)
	}
	if s.Target.Key != relayKey {
		t.Fatalf("pinning relayed repo cleared active selection: got %v, want %v", s.Target.Key, relayKey)
	}

	// Inject malformed @relay: entries, a valid path containing ':', a trailing-space path, and literal host ID "relay".
	colonPathKey := app.RepoKey{HostID: runtime.RelayHostID(parentID, "dev"), Path: "/work/repo:v2:test"}
	spacePathKey := app.RepoKey{HostID: runtime.RelayHostID(parentID, "dev"), Path: "/work/repo "}
	literalRelayIDKey := app.RepoKey{HostID: runtime.RelayHostID(parentID, "relay"), Path: "/work/app"}
	c.mu.Lock()
	c.cfg.Hosts[0].PinnedRepos = append(c.cfg.Hosts[0].PinnedRepos,
		"@relay:",
		"@relay:dev",
		"@relay::/bad",
		"@relay:dev:relative",
		"@relay:relay:mac:dev:/nested",
		"@relay:dev:/work/repo:v2:test",
		"@relay:dev:/work/repo ",
		"@relay:relay:/work/app",
	)
	if err := config.Save(c.path, &c.cfg); err != nil {
		c.mu.Unlock()
		t.Fatal(err)
	}
	c.mu.Unlock()

	// Reopening controller must reload valid relayed pins (including literal target ID "relay", colons, and trailing spaces) and ignore malformed entries.
	c.Close()
	c2, err := Open(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	pinned := c2.Snapshot().Pinned
	if !pinned[relayKey] {
		t.Fatalf("reloaded controller lost relayed pin %v: %+v", relayKey, pinned)
	}
	if !pinned[colonPathKey] {
		t.Fatalf("reloaded controller lost colon-path relayed pin %v: %+v", colonPathKey, pinned)
	}
	if !pinned[spacePathKey] {
		t.Fatalf("reloaded controller lost trailing-space relayed pin %v: %+v", spacePathKey, pinned)
	}
	if !pinned[literalRelayIDKey] {
		t.Fatalf("reloaded controller lost literal 'relay' host ID pin %v: %+v", literalRelayIDKey, pinned)
	}
	for k := range pinned {
		if k.HostID == parentID && strings.HasPrefix(k.Path, "@relay:") {
			t.Fatalf("malformed @relay: entry leaked onto parent host pin: %+v", k)
		}
		if k != relayKey && k != colonPathKey && k != spacePathKey && k != literalRelayIDKey {
			t.Fatalf("unexpected malformed pin loaded: %+v", k)
		}
	}

	// Unpinning the trailing-space and literal "relay" ID relayed repos must match and remove them cleanly.
	c2.Actions().Pin(spacePathKey)
	sUnpin := idle(t, c2, false)
	if sUnpin.Pinned[spacePathKey] {
		t.Fatalf("failed to unpin trailing-space relayed repo %+v", spacePathKey)
	}
	c2.Actions().Pin(literalRelayIDKey)
	sUnpin2 := idle(t, c2, false)
	if sUnpin2.Pinned[literalRelayIDKey] {
		t.Fatalf("failed to unpin literal 'relay' ID relayed repo %+v", literalRelayIDKey)
	}

	// Removing a relayed host directly must fail with a friendly error and keep the parent intact.
	c2.Actions().RemoveHost(relayKey.HostID)
	s2 := idle(t, c2, true)
	if !strings.Contains(s2.Error, "Relayed hosts") {
		t.Fatalf("expected relayed remove error, got %q", s2.Error)
	}
	c2.mu.Lock()
	hostCount := len(c2.cfg.Hosts)
	c2.mu.Unlock()
	if hostCount != 1 {
		t.Fatalf("parent host was unexpectedly modified, count=%d", hostCount)
	}
}

func TestRelayedOutsideRootWorktreeRecoversAfterPauseResume(t *testing.T) {
	if goRuntime.GOOS == "windows" {
		t.Skip("relayed Linux SSH fixture uses POSIX local temp git repo paths")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "linux-app")
	outsideWT := filepath.Join(outsideRoot, "linux-app-wt")
	if err := os.MkdirAll(linuxRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(2)
	defer runner.Close()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Grove Test"},
		{"config", "user.email", "test@example.invalid"},
	} {
		if _, err := runner.Run(t.Context(), linuxRepo, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(linuxRepo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), linuxRepo, "add", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), linuxRepo, "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), linuxRepo, "worktree", "add", "-b", "feat/out", outsideWT); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()

	macCfg := config.Default()
	macCfg.Roots = []string{t.TempDir()}
	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "peer-store-wt"))
	if err != nil {
		t.Fatal(err)
	}
	relayProvider := &stubControllerRelayProvider{
		hosts: []rpc.RelayHostInfo{{
			ID:      "dev",
			Name:    "Linux Dev",
			OS:      "linux",
			PathSep: "/",
			Status:  string(app.HostOnline),
			Online:  true,
		}},
		target: server.RelayTarget{
			ID:       "dev",
			Name:     "Linux Dev",
			OS:       "linux",
			PathSep:  "/",
			Roots:    []string{linuxRoot},
			Services: linuxSvcs,
			Bus:      linuxBus,
		},
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:        macCfg,
		Store:         store,
		ServerName:    "Work Mac",
		Version:       "0.7.0",
		RelayProvider: relayProvider,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ph.Close()
	statuses, err := ph.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start PeerHost: %+v %v", statuses, err)
	}
	pw, err := ph.OpenPairingWindow(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	c, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	c.Actions().Preview(pw.InviteURI)
	inv := waitState(t, c, func(s State) bool { return s.Invitation != nil }).Invitation
	c.Actions().Pair(inv.ID, "Work Mac", nil)

	var relayHostID string
	waitState(t, c, func(s State) bool {
		for _, h := range s.Hosts {
			if h.Meta.RelayParentID != "" && h.Status == app.HostOnline && len(h.Repos) == 1 && len(h.Repos[0].Worktrees) >= 2 {
				relayHostID = h.Meta.ID
				return true
			}
		}
		return false
	})

	wtKey := app.RepoKey{HostID: relayHostID, Path: outsideWT}
	c.Actions().Select(wtKey)
	s0 := waitState(t, c, func(s State) bool {
		return s.Target.Key == wtKey && !s.Loading && s.CanWrite && s.Error == ""
	})
	if !s0.CanWrite {
		t.Fatalf("expected outside-root linked worktree to be writable, got %+v", s0)
	}

	// Pause and Resume: new relay session starts with empty knownWorktrees until initial ScanAll completes;
	// Controller must recover cleanly instead of getting stuck on permission denied.
	for range 3 {
		c.Pause()
		waitState(t, c, func(s State) bool {
			for _, h := range s.Hosts {
				if h.Meta.ID == relayHostID {
					return h.Status == app.HostOffline
				}
			}
			return false
		})
		c.ResumeNow()
		sResumed := waitState(t, c, func(s State) bool {
			return s.Target.Key == wtKey && !s.Loading && s.CanWrite && s.Error == ""
		})
		if !sResumed.CanWrite || sResumed.Error != "" {
			t.Fatalf("outside-root worktree did not recover after Pause/Resume: %+v", sResumed)
		}
		// Selecting an outside-root linked worktree must NOT duplicate it as a top-level entry in Repos.
		for _, h := range sResumed.Hosts {
			if h.Meta.ID == relayHostID && len(h.Repos) != 1 {
				t.Fatalf("outside-root worktree duplicated in relay host Repos: got %d (%+v)", len(h.Repos), h.Repos)
			}
		}
	}

	// Pin the selected relayed worktree, then have Mac remove/disable the relayed host:
	// Controller must clear Target/Repo/Changes/CanWrite while keeping persisted Pinned intact.
	c.Actions().Pin(wtKey)
	waitState(t, c, func(s State) bool { return s.Busy == "" && s.Pinned[wtKey] })
	relayProvider.SetHosts(nil)
	ph.Handler().CloseRelaySessions("dev")
	ph.Handler().BroadcastRelayHosts(nil)
	sCleared := waitState(t, c, func(s State) bool { return len(s.Hosts) == 1 })
	if sCleared.Target.Key != (app.RepoKey{}) || sCleared.Repo.Path != "" || sCleared.CanWrite {
		t.Fatalf("removing relayed host left stale selection: target=%+v repo=%q canWrite=%v", sCleared.Target.Key, sCleared.Repo.Path, sCleared.CanWrite)
	}
	if !sCleared.Pinned[wtKey] {
		t.Fatalf("removing relayed host wiped persisted pin %+v", wtKey)
	}
}

func TestOpenColdStartHidesDisabledPeer(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Hosts = []config.HostConfig{{
		ID:              "mac-disabled",
		Name:            "Disabled Mac",
		Kind:            config.HostKindPeer,
		Enabled:         false,
		Address:         "127.0.0.1:29418",
		CertFingerprint: "sha256:" + strings.Repeat("bb", 32),
	}}
	if err := config.Save(filepath.Join(dir, "config.toml"), cfg); err != nil {
		t.Fatal(err)
	}
	c, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if snap := c.Snapshot(); len(snap.Hosts) != 0 {
		t.Fatalf("cold start leaked disabled Peer host into Snapshot().Hosts: %+v", snap.Hosts)
	}
}
