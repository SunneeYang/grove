package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/pathguard"
	"grove/internal/remote/rpc"
)

// Config configures a remote RPC Handler serving Grove's core app.Services.
type Config struct {
	AppConfig       *config.Config
	Services        *app.Services          // optional; created if nil
	Bus             *eventbus.Bus          // optional; created if nil
	Watcher         *workspace.RepoWatcher // optional
	LockedRoots     bool                   // true in Peer/Daemon mode; false in standalone SSH stdio mode
	ServerName      string
	Version         string
	DaemonManaged   string
	OnShutdown      func(reason string) bool
	FallbackAskPass gitexec.AskPassHandler
}

type netOpKey struct{}

type activeNetOp struct {
	conn            *rpc.Conn
	parentRequestID uint64
	hostAction      string
	ctx             context.Context
}

type activeSession struct {
	handler  *Handler
	conn     *rpc.Conn
	slimWire atomic.Bool

	mu             sync.RWMutex
	cfg            *config.Config
	svc            *app.Services
	bus            *eventbus.Bus
	guard          *pathguard.Guard
	ownsServices   bool
	knownWorktrees map[string][]string
}

// Handler wires all 10 app.Services over multiplexed *rpc.Conn connections with
// pathguard enforcement, security exclusions, AskPass reverse bridging, and event/watcher forwarding.
type Handler struct {
	baseCfg         *config.Config
	lockedRoots     bool
	serverName      string
	version         string
	daemonManaged   string
	onShutdown      func(reason string) bool
	fallbackAskPass gitexec.AskPassHandler

	mu             sync.RWMutex
	svc            *app.Services
	bus            *eventbus.Bus
	watcher        *workspace.RepoWatcher
	guard          *pathguard.Guard
	ownsServices   bool
	knownWorktrees map[string][]string
	sessions       map[*activeSession]struct{}
	closed         bool

	activeRPCs sync.WaitGroup
}

// NewHandler creates a Handler ready to serve one or more RPC connections.
func NewHandler(cfg Config) (*Handler, error) {
	appCfg := config.Default()
	if cfg.AppConfig != nil {
		cp := cfg.AppConfig.Clone()
		appCfg = &cp
	}
	guard, err := pathguard.New(appCfg.Roots)
	if err != nil {
		return nil, fmt.Errorf("init pathguard: %w", err)
	}
	serverName := strings.TrimSpace(cfg.ServerName)
	if serverName == "" {
		if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
			serverName = host
		} else {
			serverName = "grove-host"
		}
	}
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultVersion
	}
	bus := cfg.Bus
	if bus == nil {
		bus = eventbus.New()
	}

	h := &Handler{
		baseCfg:         appCfg,
		lockedRoots:     cfg.LockedRoots,
		serverName:      serverName,
		version:         version,
		daemonManaged:   cfg.DaemonManaged,
		onShutdown:      cfg.OnShutdown,
		fallbackAskPass: cfg.FallbackAskPass,
		bus:             bus,
		watcher:         cfg.Watcher,
		guard:           guard,
		knownWorktrees:  make(map[string][]string),
		sessions:        make(map[*activeSession]struct{}),
	}

	if cfg.Services != nil {
		h.svc = cfg.Services
	} else {
		h.svc = app.NewServices(appCfg, bus)
		h.ownsServices = true
	}

	return h, nil
}

// Roots returns the canonical root directories currently enforced by the shared pathguard.
func (h *Handler) Roots() []string {
	h.mu.RLock()
	g := h.guard
	h.mu.RUnlock()
	return g.Roots()
}

// UpdateRoots updates the shared pathguard roots (e.g. after config reload in Peer mode).
func (h *Handler) UpdateRoots(roots []string) error {
	g, err := pathguard.New(roots)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var flattened []string
	for _, list := range h.knownWorktrees {
		flattened = append(flattened, list...)
	}
	g.SetKnownWorktrees(flattened)
	h.guard = g
	h.baseCfg.Roots = g.Roots()
	return nil
}

// SetWatcher attaches or replaces the repository watcher used to track scanned repos.
func (h *Handler) SetWatcher(w *workspace.RepoWatcher) {
	h.mu.Lock()
	h.watcher = w
	h.mu.Unlock()
}

// AskPassHandler returns the server's reverse AskPass handler for wiring or tests.
func (h *Handler) AskPassHandler() gitexec.AskPassHandler {
	return h.handleAskPass
}

// NotifyWatcherChange pushes a TopicWatcher notification to all sessions permitted to access repoPath.
func (h *Handler) NotifyWatcherChange(repoPath string) {
	if repoPath == "" {
		return
	}
	h.mu.RLock()
	sessions := make([]*activeSession, 0, len(h.sessions))
	for s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.mu.RUnlock()

	ev := WatcherEvent{RepoPath: repoPath}
	for _, s := range sessions {
		if _, err := s.allowRepo(repoPath); err == nil {
			_ = s.conn.Notify(rpc.TopicWatcher, ev)
		}
	}
}

// WaitActiveRPCs blocks until all currently running non-shutdown RPC handlers complete.
func (h *Handler) WaitActiveRPCs() {
	h.activeRPCs.Wait()
}

// Close closes all active RPC sessions and any Handler-owned services and AskPass server.
func (h *Handler) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	sessions := make([]*activeSession, 0, len(h.sessions))
	for s := range h.sessions {
		sessions = append(sessions, s)
	}
	owns := h.ownsServices
	svc := h.svc
	h.mu.Unlock()

	for _, s := range sessions {
		_ = s.conn.Close()
	}
	if owns && svc != nil {
		svc.Close()
	}
	return nil
}

// ServeConn serves a single RPC connection until EOF, transport error, or ctx cancellation.
func (h *Handler) ServeConn(ctx context.Context, rwc io.ReadWriteCloser) error {
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		_ = rwc.Close()
		return rpc.ErrConnClosed
	}
	baseCfg := h.baseCfg.Clone()
	sess := &activeSession{
		handler:        h,
		cfg:            &baseCfg,
		svc:            h.svc,
		bus:            h.bus,
		guard:          h.guard,
		knownWorktrees: make(map[string][]string),
	}
	h.mu.RUnlock()

	mux := rpc.NewMux()
	sess.registerHandlers(mux)

	// Bind sess.conn before NewConn starts readLoop so the first RPC (session.Hello) cannot race with it.
	conn := rpc.NewConn(rwc, rpc.WithMux(mux), func(c *rpc.Conn) {
		sess.conn = c
	})

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = conn.Close()
		return rpc.ErrConnClosed
	}
	h.sessions[sess] = struct{}{}
	h.mu.Unlock()

	stopForward := sess.startEventForwarder(h.bus)

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})

	<-conn.Done()
	stopCancel()
	stopForward()

	h.mu.Lock()
	delete(h.sessions, sess)
	h.mu.Unlock()

	sess.cleanup()
	err := conn.Err()
	if errors.Is(err, io.EOF) || errors.Is(err, rpc.ErrConnClosed) || ctx.Err() != nil {
		return nil
	}
	return err
}

func (s *activeSession) startEventForwarder(bus *eventbus.Bus) func() {
	if bus == nil {
		return func() {}
	}
	ch, unsub := bus.Subscribe(64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range ch {
			if ev.RepoPath != "" {
				if _, err := s.allowRepo(ev.RepoPath); err != nil {
					continue
				}
			}
			_ = s.conn.Notify(rpc.TopicEvent, rpc.EncodeEvent(ev))
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			unsub()
			<-done
		})
	}
}

func (s *activeSession) cleanup() {
	s.mu.Lock()
	owns := s.ownsServices
	svc := s.svc
	s.ownsServices = false
	s.mu.Unlock()

	if owns && svc != nil {
		svc.Close()
	}
}

func (s *activeSession) current() (*app.Services, *pathguard.Guard, *config.Config) {
	s.mu.RLock()
	owns := s.ownsServices
	svc, g, cfg := s.svc, s.guard, s.cfg
	s.mu.RUnlock()
	if s.handler.lockedRoots && !owns {
		s.handler.mu.RLock()
		svc, g, cfg = s.handler.svc, s.handler.guard, s.handler.baseCfg
		s.handler.mu.RUnlock()
	}
	return svc, g, cfg
}

func (s *activeSession) hasLockedSubset() bool {
	if !s.handler.lockedRoots {
		return false
	}
	s.mu.RLock()
	owns := s.ownsServices
	s.mu.RUnlock()
	return owns
}

func (s *activeSession) sharedGuard() *pathguard.Guard {
	s.handler.mu.RLock()
	g := s.handler.guard
	s.handler.mu.RUnlock()
	return g
}

func (s *activeSession) allowedByBaseGuard(baseGuard *pathguard.Guard, resolved string) error {
	if _, err := baseGuard.AllowRepo(resolved); err == nil {
		return nil
	}
	// Allow a linked worktree outside server roots only while its owning repo remains inside baseGuard.
	samePath := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	s.mu.RLock()
	var owners []string
	for repoPath, wts := range s.knownWorktrees {
		for _, wt := range wts {
			if samePath(wt, resolved) {
				owners = append(owners, repoPath)
				break
			}
			if eval, err := filepath.EvalSymlinks(wt); err == nil && samePath(eval, resolved) {
				owners = append(owners, repoPath)
				break
			}
		}
	}
	s.mu.RUnlock()
	for _, owner := range owners {
		if _, err := baseGuard.AllowRepo(owner); err == nil {
			return nil
		}
	}
	return pathguard.ErrPathOutsideRoots
}

func (s *activeSession) updateKnownWorktrees(repoPath string, worktrees []model.WorktreeInfo) {
	paths := make([]string, 0, len(worktrees))
	for _, wt := range worktrees {
		if wt.Path != "" {
			paths = append(paths, wt.Path)
		}
	}
	s.setRepoWorktrees(repoPath, paths)
}

func (s *activeSession) addKnownWorktree(repoPath, wtPath string) {
	if wtPath == "" {
		return
	}
	s.mu.Lock()
	if s.handler.lockedRoots && !s.ownsServices {
		s.mu.Unlock()
		s.handler.mu.Lock()
		list := s.handler.knownWorktrees[repoPath]
		if !slices.Contains(list, wtPath) {
			s.handler.knownWorktrees[repoPath] = append(list, wtPath)
		}
		s.handler.applyKnownWorktreesLocked()
		s.handler.mu.Unlock()
		return
	}
	list := s.knownWorktrees[repoPath]
	if !slices.Contains(list, wtPath) {
		s.knownWorktrees[repoPath] = append(list, wtPath)
	}
	s.applyKnownWorktreesLocked()
	s.mu.Unlock()
}

func (s *activeSession) setRepoWorktrees(repoPath string, paths []string) {
	s.mu.Lock()
	if s.handler.lockedRoots && !s.ownsServices {
		s.mu.Unlock()
		s.handler.mu.Lock()
		s.handler.knownWorktrees[repoPath] = slices.Clone(paths)
		s.handler.applyKnownWorktreesLocked()
		s.handler.mu.Unlock()
		return
	}
	s.knownWorktrees[repoPath] = slices.Clone(paths)
	s.applyKnownWorktreesLocked()
	s.mu.Unlock()
}

func (s *activeSession) replaceAllKnownWorktrees(repos []model.RepoSummary) {
	next := make(map[string][]string, len(repos))
	for _, repo := range repos {
		var paths []string
		for _, wt := range repo.Worktrees {
			if wt.Path != "" {
				paths = append(paths, wt.Path)
			}
		}
		next[repo.Path] = paths
	}
	s.mu.Lock()
	if s.handler.lockedRoots && !s.ownsServices {
		s.mu.Unlock()
		s.handler.mu.Lock()
		s.handler.knownWorktrees = next
		s.handler.applyKnownWorktreesLocked()
		w := s.handler.watcher
		s.handler.mu.Unlock()
		if w != nil {
			w.SetRepos(repos)
		}
		return
	}
	s.knownWorktrees = next
	s.applyKnownWorktreesLocked()
	s.mu.Unlock()
	s.handler.mu.RLock()
	w := s.handler.watcher
	s.handler.mu.RUnlock()
	if w != nil {
		w.SetRepos(repos)
	}
}

func (h *Handler) applyKnownWorktreesLocked() {
	var all []string
	for _, list := range h.knownWorktrees {
		all = append(all, list...)
	}
	h.guard.SetKnownWorktrees(all)
}

func (s *activeSession) applyKnownWorktreesLocked() {
	var all []string
	for _, list := range s.knownWorktrees {
		all = append(all, list...)
	}
	s.guard.SetKnownWorktrees(all)
}

func (h *Handler) handleAskPass(ctx context.Context, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	op, _ := ctx.Value(netOpKey{}).(*activeNetOp)
	if op == nil {
		if h.fallbackAskPass != nil {
			return h.fallbackAskPass(ctx, req)
		}
		return gitexec.AskPassResponse{Cancelled: true}, nil
	}

	callCtx, cancel := context.WithCancel(ctx)
	stopParent := context.AfterFunc(op.ctx, cancel)
	defer func() {
		stopParent()
		cancel()
	}()

	var wireResp rpc.AskPassPromptResponse
	err := op.conn.Call(callCtx, rpc.MethodAskPassPrompt, rpc.AskPassPromptRequest{
		ParentRequestID: op.parentRequestID,
		HostAction:      op.hostAction,
		Prompt:          req.Prompt,
		Kind:            req.Kind,
		IsSecret:        req.IsSecret,
	}, &wireResp)
	if err != nil {
		return gitexec.AskPassResponse{Cancelled: true}, err
	}
	return gitexec.AskPassResponse{
		Value:     wireResp.Value,
		Cancelled: wireResp.Cancelled,
	}, nil
}

func decodeParams[T any](req *rpc.Request) (T, error) {
	var v T
	if len(req.Params) == 0 || string(req.Params) == "null" {
		return v, nil
	}
	if err := json.Unmarshal(req.Params, &v); err != nil {
		return v, fmt.Errorf("decode %s params: %w", req.Method, err)
	}
	return v, nil
}

func (s *activeSession) allowRepo(raw string) (string, error) {
	_, g, _ := s.current()
	lockedSubset := s.hasLockedSubset()
	resolved, err := g.AllowRepo(raw)
	if err == nil {
		if lockedSubset {
			if err := s.allowedByBaseGuard(s.sharedGuard(), resolved); err != nil {
				return "", fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
			}
		}
		return resolved, nil
	}
	if errors.Is(err, pathguard.ErrPathOutsideRoots) || errors.Is(err, pathguard.ErrInvalidPath) {
		return "", fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
	}
	if errors.Is(err, fs.ErrNotExist) {
		if !pathWithinRoots(g, raw) || (lockedSubset && !pathWithinRoots(s.sharedGuard(), raw)) {
			return "", fmt.Errorf("%w: %s", rpc.ErrPermissionDenied, raw)
		}
		return "", err
	}
	return "", fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
}

func pathWithinRoots(g *pathguard.Guard, raw string) bool {
	if g == nil || strings.TrimSpace(raw) == "" {
		return false
	}
	for _, root := range g.Roots() {
		if filepath.Clean(raw) == root {
			return true
		}
		if _, err := g.AllowWorktreeTarget(root, raw); err == nil {
			return true
		}
	}
	return false
}

func allowRelFilePath(p string, allowEmpty bool) error {
	if p == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%w: empty file path", rpc.ErrPermissionDenied)
	}
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') || strings.HasPrefix(p, "/") {
		return fmt.Errorf("%w: invalid relative file path %q", rpc.ErrPermissionDenied, p)
	}
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return fmt.Errorf("%w: file path escapes repo %q", rpc.ErrPermissionDenied, p)
	}
	return nil
}

func allowRelFilePaths(paths []string) error {
	for _, p := range paths {
		if err := allowRelFilePath(p, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *activeSession) allowWorktreeCreateTarget(repoPath, branchName, targetPath string) (string, string, error) {
	resolvedRepo, err := s.allowRepo(repoPath)
	if err != nil {
		return "", "", err
	}
	_, g, cfg := s.current()
	effectiveTarget := targetPath
	if effectiveTarget == "" {
		tmpl := "{repo}-{branch}"
		if cfg != nil && cfg.WorktreeTemplate != "" {
			tmpl = cfg.WorktreeTemplate
		}
		effectiveTarget = strings.NewReplacer(
			"{repo}", filepath.Base(resolvedRepo),
			"{branch}", strings.ReplaceAll(branchName, "/", "-"),
		).Replace(tmpl)
		if !filepath.IsAbs(effectiveTarget) {
			effectiveTarget = filepath.Join(filepath.Dir(resolvedRepo), effectiveTarget)
		}
	}
	resolvedTarget, err := g.AllowWorktreeTarget(resolvedRepo, effectiveTarget)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
	}
	if s.hasLockedSubset() {
		if _, err := s.sharedGuard().AllowWorktreeTarget(resolvedRepo, resolvedTarget); err != nil {
			return "", "", fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
		}
	}
	return resolvedRepo, resolvedTarget, nil
}

func (s *activeSession) registerHandlers(mux *rpc.Mux) {
	wrap := func(method string, fn rpc.Handler) {
		mux.Handle(method, func(ctx context.Context, req *rpc.Request) (any, error) {
			s.handler.activeRPCs.Add(1)
			defer s.handler.activeRPCs.Done()

			if action, isNet := NetworkOpAction(method); isNet {
				reqID, _ := rpc.RequestIDFromContext(ctx)
				if reqID == 0 {
					reqID = req.ID
				}
				op := &activeNetOp{
					conn:            s.conn,
					parentRequestID: reqID,
					hostAction:      action,
					ctx:             ctx,
				}
				// The Git helper is a subprocess. Carry this exact parent RPC
				// across its loopback request even when several clients fetch.
				ap, err := gitexec.NewAskPassServer(func(call context.Context, prompt gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
					return s.handler.handleAskPass(context.WithValue(call, netOpKey{}, op), prompt)
				})
				if err != nil {
					return nil, err
				}
				defer ap.Close()
				ctx = gitexec.WithAskPass(context.WithValue(ctx, netOpKey{}, op), ap)
			} else {
				ctx = gitexec.WithNoAskPass(ctx)
			}
			return fn(ctx, req)
		})
	}

	deny := func(method string) {
		mux.Handle(method, func(_ context.Context, _ *rpc.Request) (any, error) {
			return nil, fmt.Errorf("%w: %s is disabled on remote hosts", rpc.ErrPermissionDenied, method)
		})
	}

	// Session & daemon methods.
	wrap(rpc.MethodSessionHello, s.handleHello)
	wrap(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) {
		return struct{}{}, nil
	})
	wrap(MethodSessionToolchain, func(ctx context.Context, _ *rpc.Request) (any, error) {
		svc, _, cfg := s.current()
		return FromToolchainInfo(svc.ResolveToolchain(ctx, cfg)), nil
	})
	// daemon.Shutdown intentionally bypasses activeRPCs so drain does not deadlock on itself.
	mux.Handle(rpc.MethodDaemonShutdown, func(_ context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[rpc.DaemonShutdownRequest](req)
		if err != nil {
			return nil, err
		}
		if s.handler.onShutdown == nil {
			return nil, fmt.Errorf("%w: shutdown not supported in this mode", rpc.ErrPermissionDenied)
		}
		return rpc.DaemonShutdownResponse{Accepted: s.handler.onShutdown(p.Reason)}, nil
	})

	// Hard security exclusions: external launches & auth write/keychain/SSH methods.
	deny(MethodWorkspaceOpenExternal)
	deny(MethodWorkspaceOpenExternalApp)
	deny(MethodWorkspaceRevealInFileManager)
	deny(MethodWorkspaceOpenURL)
	deny(MethodAuthSetGlobalIdentity)
	deny(MethodAuthGetCredentialHelper)
	deny(MethodAuthEnsureCredentialHelper)
	deny(MethodAuthCheckHTTPSCredential)
	deny(MethodAuthSaveHTTPSCredential)
	deny(MethodAuthDeleteHTTPSCredential)

	// Workspace methods.
	wrap(MethodWorkspaceScanAll, func(ctx context.Context, _ *rpc.Request) (any, error) {
		svc, _, _ := s.current()
		repos, err := svc.Workspace.ScanAll(ctx)
		if err == nil {
			if s.hasLockedSubset() {
				repos = slices.DeleteFunc(repos, func(r model.RepoSummary) bool {
					_, aerr := s.allowRepo(r.Path)
					return aerr != nil
				})
			}
			s.replaceAllKnownWorktrees(repos)
		}
		return repos, err
	})
	wrap(MethodWorkspaceDiscover, func(ctx context.Context, _ *rpc.Request) (any, error) {
		svc, _, _ := s.current()
		locs, err := svc.Workspace.Discover(ctx)
		if err == nil && s.hasLockedSubset() {
			locs = slices.DeleteFunc(locs, func(loc workspace.RepoLocation) bool {
				_, aerr := s.allowRepo(loc.Path)
				return aerr != nil
			})
		}
		return locs, err
	})
	wrap(MethodWorkspaceRefreshRepo, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		repo, err := svc.Workspace.RefreshRepo(ctx, resolved)
		if err == nil {
			s.updateKnownWorktrees(repo.Path, repo.Worktrees)
		}
		return OpResult[model.RepoSummary]{Value: repo, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodWorkspaceGetCached, func(_ context.Context, _ *rpc.Request) (any, error) {
		svc, _, _ := s.current()
		repos := svc.Workspace.GetCached()
		if s.hasLockedSubset() {
			repos = slices.DeleteFunc(repos, func(r model.RepoSummary) bool {
				_, aerr := s.allowRepo(r.Path)
				return aerr != nil
			})
		}
		return repos, nil
	})
	wrap(MethodWorkspaceSetGroupOrder, func(_ context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[SetGroupOrderReq](req)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		svc.Workspace.SetGroupOrder(p.Order)
		return struct{}{}, nil
	})
	wrap(MethodWorkspaceFetch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[PathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.Path)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Workspace.Fetch(ctx, resolved)
	})
	wrap(MethodWorkspaceBatchFetch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved := make([]string, len(p.RepoPaths))
		for i, rp := range p.RepoPaths {
			r, err := s.allowRepo(rp)
			if err != nil {
				return nil, err
			}
			resolved[i] = r
		}
		svc, _, _ := s.current()
		res, err := svc.Workspace.BatchFetch(ctx, resolved)
		return OpResult[model.BatchResult]{Value: res, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodWorkspaceBatchPullFF, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved := make([]string, len(p.RepoPaths))
		for i, rp := range p.RepoPaths {
			r, err := s.allowRepo(rp)
			if err != nil {
				return nil, err
			}
			resolved[i] = r
		}
		svc, _, _ := s.current()
		res, err := svc.Workspace.BatchPullFF(ctx, resolved)
		return OpResult[model.BatchResult]{Value: res, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodWorkspaceCheckPathExists, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[PathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return ExistsResp{Exists: false}, nil
			}
			return nil, err
		}
		svc, _, _ := s.current()
		exists, err := svc.Workspace.CheckPathExists(ctx, resolved)
		return ExistsResp{Exists: exists}, err
	})

	// Worktree methods.
	wrap(MethodWorktreeList, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		wts, err := svc.Worktree.List(ctx, resolved)
		if err == nil {
			s.updateKnownWorktrees(resolved, wts)
		}
		return wts, err
	})
	wrap(MethodWorktreeCreate, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[WorktreeCreateReq](req)
		if err != nil {
			return nil, err
		}
		resolvedRepo, resolvedTarget, err := s.allowWorktreeCreateTarget(p.RepoPath, p.Opts.Branch, p.Opts.TargetPath)
		if err != nil {
			return nil, err
		}
		opts := p.Opts
		opts.TargetPath = resolvedTarget
		svc, _, _ := s.current()
		wt, err := svc.Worktree.Create(ctx, resolvedRepo, opts)
		if err == nil {
			s.addKnownWorktree(resolvedRepo, wt.Path)
		}
		return wt, err
	})
	removeWorktree := func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[WorktreeSafeRemoveReq](req)
		if err != nil {
			return nil, err
		}
		if req.Method == MethodWorktreeRemoveChecked && (p.Opts.ExpectedBranch == "" || p.Opts.ExpectedHead == "" || p.Opts.Force || p.Opts.DeleteBranch) {
			return nil, errors.New("checked removal requires a branch and HEAD without force or branch deletion")
		}
		resolvedRepo, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		resolvedWT, err := s.allowRepo(p.WorktreePath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Worktree.SafeRemove(ctx, resolvedRepo, resolvedWT, p.Opts)
	}
	wrap(MethodWorktreeSafeRemove, removeWorktree)
	wrap(MethodWorktreeRemoveChecked, removeWorktree)

	// Diff methods.
	wrap(MethodDiffReviewChanges, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[ReviewChangesReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		reviewer, ok := svc.Diff.(diff.Reviewer)
		if !ok {
			return nil, rpc.ErrMethodNotFound
		}
		return reviewer.ReviewChanges(ctx, resolved, p.Options)
	})
	wrap(MethodDiffListChanges, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Diff.ListChanges(ctx, resolved)
	})
	wrap(MethodDiffGetFileDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[GetFileDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		publish, finalize := s.prepareDiffStream(req, p.Opts)
		res, err := svc.Diff.GetFileDiff(ctx, resolved, p.FilePath, p.Opts.ToDiffOptions(publish))
		if err != nil {
			return res, err
		}
		return finalize(res), nil
	})
	wrap(MethodDiffGetCommitFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitHashReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Diff.GetCommitFiles(ctx, resolved, p.CommitHash)
	})
	wrap(MethodDiffGetCommitFileDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitFileDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		publish, finalize := s.prepareDiffStream(req, p.Opts)
		res, err := svc.Diff.GetCommitFileDiff(ctx, resolved, p.CommitHash, p.FilePath, p.Opts.ToDiffOptions(publish))
		if err != nil {
			return res, err
		}
		return finalize(res), nil
	})
	wrap(MethodDiffGetRangeDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RangeDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Diff.GetRangeDiff(ctx, resolved, p.FromRef, p.ToRef)
	})
	wrap(MethodDiffGetRangeFileDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RangeFileDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		publish, finalize := s.prepareDiffStream(req, p.Opts)
		res, err := svc.Diff.GetRangeFileDiff(ctx, resolved, p.FromRef, p.ToRef, p.FilePath, p.Opts.ToDiffOptions(publish))
		if err != nil {
			return res, err
		}
		return finalize(res), nil
	})
	wrap(MethodDiffStageFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[FilePathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePaths(p.Paths); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Diff.StageFiles(ctx, resolved, p.Paths)
	})
	wrap(MethodDiffUnstageFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[FilePathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePaths(p.Paths); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Diff.UnstageFiles(ctx, resolved, p.Paths)
	})
	wrap(MethodDiffStageHunk, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StageHunkReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Diff.StageHunk(ctx, resolved, p.FilePath, p.Hunk, p.Unstage)
	})
	wrap(MethodDiffDiscardFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[FilePathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePaths(p.Paths); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Diff.DiscardFiles(ctx, resolved, p.Paths)
	})
	wrap(MethodDiffDiscardHunk, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[DiscardHunkReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Diff.DiscardHunk(ctx, resolved, p.FilePath, p.Hunk)
	})
	wrap(MethodDiffCommit, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		hash, err := svc.Diff.Commit(ctx, resolved, p.Opts)
		return StringResp{Value: hash}, err
	})
	wrap(MethodDiffPush, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[PushReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		out, err := svc.Diff.Push(ctx, resolved, p.Opts)
		return OpResult[string]{Value: out, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodDiffBuildMRURL, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[BuildMRURLReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		u, err := svc.Diff.BuildMRURL(ctx, resolved, p.BaseBranch)
		return StringResp{Value: u}, err
	})

	// History methods.
	wrap(MethodHistoryListCommits, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[ListCommitsReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.Query.FilePath, true); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		items, err := svc.History.ListCommits(ctx, resolved, p.Query)
		if err == nil && s.slimWire.Load() && len(items) > 0 {
			items = slices.Clone(items)
			for i := range items {
				items[i].Graph = nil
			}
		}
		return items, err
	})
	wrap(MethodHistoryGetCommitDetail, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitHashReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.History.GetCommitDetail(ctx, resolved, p.CommitHash)
	})
	wrap(MethodHistoryGetCommitFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitHashReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.History.GetCommitFiles(ctx, resolved, p.CommitHash)
	})
	wrap(MethodHistoryGetCommitFileDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitFileDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		publish, finalize := s.prepareDiffStream(req, p.Opts)
		res, err := svc.History.GetCommitFileDiff(ctx, resolved, p.CommitHash, p.FilePath, p.Opts.ToDiffOptions(publish))
		if err != nil {
			return res, err
		}
		return finalize(res), nil
	})

	// Branch methods.
	wrapBranchOp := func(res model.BranchOpResult, err error) OpResult[model.BranchOpResult] {
		return OpResult[model.BranchOpResult]{Value: res, Err: rpc.EncodeError(err)}
	}
	wrap(MethodBranchListBranches, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Branch.ListBranches(ctx, resolved)
	})
	wrap(MethodBranchListTags, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[ListTagsReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Branch.ListTags(ctx, resolved, p.Limit)
	})
	inProgressOperation := func(ctx context.Context, path string) (model.RepoOperationState, error) {
		resolved, err := s.allowRepo(path)
		if err != nil {
			return model.RepoOperationState{}, err
		}
		svc, _, _ := s.current()
		return svc.Branch.InProgressOperation(ctx, resolved)
	}
	wrap(MethodBranchInProgressOperation, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		return inProgressOperation(ctx, p.RepoPath)
	})
	wrap(rpc.MethodBranchInProgressOperations, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathsReq](req)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		results := app.ReadRepoOperations(ctx, p.RepoPaths, svc.ScanConcurrency, inProgressOperation)
		return results, ctx.Err()
	})
	wrap(MethodBranchOperationState, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Branch.OperationState(ctx, resolved)
	})
	wrap(MethodBranchOperationStateWithProgress, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		st, prog, err := svc.Branch.OperationStateWithProgress(ctx, resolved)
		return OperationStateWithProgressResp{State: st, Progress: prog}, err
	})
	wrap(MethodBranchResolveRefSHA, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		sha, err := svc.Branch.ResolveRefSHA(ctx, resolved, p.Ref)
		return StringResp{Value: sha}, err
	})
	wrap(MethodBranchSwitch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Switch(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchCheckoutCommit, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.CheckoutCommit(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchStashAndSwitch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashAndSwitchReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.StashAndSwitch(ctx, resolved, p.TargetRef, p.Detach)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchCreateBranch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CreateBranchReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.CreateBranch(ctx, resolved, p.Name, p.StartPoint, p.Checkout)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchDeleteBranch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[DeleteBranchReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.DeleteBranch(ctx, resolved, p.Name, p.Force, p.RemoteRef)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchRenameBranch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RenameBranchReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.RenameBranch(ctx, resolved, p.OldName, p.NewName)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchCreateTag, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CreateTagReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.CreateTag(ctx, resolved, p.TagName, p.TargetCommit, p.Message)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchDeleteTag, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[DeleteTagReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.DeleteTag(ctx, resolved, p.TagName, p.DeleteRemote)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchPushBranch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.PushBranch(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchPushTag, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.PushTag(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchPushAllTags, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.PushAllTags(ctx, resolved)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchPull, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[PullReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Pull(ctx, resolved, p.Strategy)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchFastForward, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.FastForward(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchFastForwardBranchTo, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[FastForwardBranchToReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.FastForwardBranchTo(ctx, resolved, p.TargetLocalBranch, p.SourceRef)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchMerge, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[MergeReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Merge(ctx, resolved, p.TargetRef, p.NoFF)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchMergeBranchInto, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[MergeBranchIntoReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.MergeBranchInto(ctx, resolved, p.SourceRef, p.TargetLocalBranch, p.NoFF)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchRebase, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Rebase(ctx, resolved, p.Ref)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchRebaseBranchOnto, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RebaseBranchOntoReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.RebaseBranchOnto(ctx, resolved, p.SourceLocalBranch, p.OntoRef)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchContinueOperation, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.ContinueOperation(ctx, resolved)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchAbortOperation, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Branch.AbortOperation(ctx, resolved)
	})
	wrap(MethodBranchCherryPick, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitHashReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.CherryPick(ctx, resolved, p.CommitHash)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchRevert, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[CommitHashReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Revert(ctx, resolved, p.CommitHash)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodBranchReset, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[ResetReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Branch.Reset(ctx, resolved, p.CommitHash, p.Mode)
		return wrapBranchOp(res, err), nil
	})

	// Stash methods.
	wrap(MethodStashList, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Stash.List(ctx, resolved)
	})
	wrap(MethodStashSave, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashSaveReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePaths(p.Opts.Paths); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		out, err := svc.Stash.Save(ctx, resolved, p.Opts)
		return StringResp{Value: out}, err
	})
	wrap(MethodStashApply, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Stash.Apply(ctx, resolved, p.StashRef)
	})
	wrap(MethodStashPop, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Stash.Pop(ctx, resolved, p.StashRef)
	})
	wrap(MethodStashDrop, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.Stash.Drop(ctx, resolved, p.StashRef)
	})
	wrap(MethodStashGetFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashRefReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.Stash.GetFiles(ctx, resolved, p.StashRef)
	})
	wrap(MethodStashGetFileDiff, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[StashFileDiffReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		publish, finalize := s.prepareDiffStream(req, p.Opts)
		res, err := svc.Stash.GetFileDiff(ctx, resolved, p.StashRef, p.FilePath, p.Opts.ToDiffOptions(publish))
		if err != nil {
			return res, err
		}
		return finalize(res), nil
	})

	// GitFlow methods.
	wrap(MethodGitFlowDetect, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.GitFlow.Detect(ctx, resolved)
	})
	wrap(MethodGitFlowInit, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[GitFlowInitReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.GitFlow.Init(ctx, resolved, p.Cfg)
	})
	wrap(MethodGitFlowStart, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[GitFlowStartReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.GitFlow.Start(ctx, resolved, p.Kind, p.Name)
		return wrapBranchOp(res, err), nil
	})
	wrap(MethodGitFlowFinish, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[GitFlowFinishReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.GitFlow.Finish(ctx, resolved, p.Kind, p.Name, p.Opts)
		return wrapBranchOp(res, err), nil
	})

	// LFS methods.
	wrap(MethodLFSStatus, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		st, err := svc.LFS.Status(ctx, resolved)
		return OpResult[model.LFSStatus]{Value: st, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodLFSListTrackedFiles, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.LFS.ListTrackedFiles(ctx, resolved)
	})
	wrap(MethodLFSListLocks, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return svc.LFS.ListLocks(ctx, resolved)
	})
	wrap(MethodLFSInstall, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.LFS.Install(ctx, resolved)
	})
	wrap(MethodLFSTrack, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSPatternReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.LFS.Track(ctx, resolved, p.Pattern)
	})
	wrap(MethodLFSUntrack, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSPatternReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.LFS.Untrack(ctx, resolved, p.Pattern)
	})
	wrap(MethodLFSLock, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSFileReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.LFS.Lock(ctx, resolved, p.FilePath)
	})
	wrap(MethodLFSUnlock, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSFileReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.FilePath, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return struct{}{}, svc.LFS.Unlock(ctx, resolved, p.FilePath, p.Force)
	})
	wrap(MethodLFSPull, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSPullReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.IncludePath, true); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		out, err := svc.LFS.Pull(ctx, resolved, p.IncludePath)
		return OpResult[string]{Value: out, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodLFSFetch, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		out, err := svc.LFS.Fetch(ctx, resolved)
		return OpResult[string]{Value: out, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodLFSPrune, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSPruneReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		out, err := svc.LFS.Prune(ctx, resolved, p.DryRun)
		return OpResult[string]{Value: out, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodLFSCheckDiffPresence, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[LFSCheckDiffPresenceReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.Target)
		if err != nil {
			return nil, err
		}
		if err := allowRelFilePath(p.Diff.Path, false); err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		return LFSCheckDiffPresenceResp{Presence: svc.LFS.CheckDiffPresence(ctx, resolved, p.Diff)}, nil
	})

	// Health methods.
	wrap(MethodHealthCheckRepo, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		report, err := svc.Health.CheckRepo(ctx, resolved)
		return OpResult[model.HealthReport]{Value: report, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodHealthCheckAll, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RepoPathsReq](req)
		if err != nil {
			return nil, err
		}
		resolved := make([]string, len(p.RepoPaths))
		for i, rp := range p.RepoPaths {
			r, err := s.allowRepo(rp)
			if err != nil {
				return nil, err
			}
			resolved[i] = r
		}
		svc, _, _ := s.current()
		reports, err := svc.Health.CheckAll(ctx, resolved)
		return OpResult[[]model.HealthReport]{Value: reports, Err: rpc.EncodeError(err)}, nil
	})
	wrap(MethodHealthRunMaintenance, func(ctx context.Context, req *rpc.Request) (any, error) {
		p, err := decodeParams[RunMaintenanceReq](req)
		if err != nil {
			return nil, err
		}
		resolved, err := s.allowRepo(p.RepoPath)
		if err != nil {
			return nil, err
		}
		svc, _, _ := s.current()
		res, err := svc.Health.RunMaintenance(ctx, resolved, p.Opts)
		return OpResult[model.MaintenanceResult]{Value: res, Err: rpc.EncodeError(err)}, nil
	})

	// Auth methods (read-only identity only).
	wrap(MethodAuthGetGlobalIdentity, func(ctx context.Context, _ *rpc.Request) (any, error) {
		svc, _, _ := s.current()
		return svc.Auth.GetGlobalIdentity(ctx)
	})
}

func expandRequestedRoots(roots []string) []string {
	home, homeErr := os.UserHomeDir()
	out := make([]string, len(roots))
	for i, raw := range roots {
		if homeErr == nil && home != "" && (raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`)) {
			out[i] = home + filepath.FromSlash(strings.ReplaceAll(raw[1:], `\`, "/"))
		} else {
			out[i] = raw
		}
	}
	return out
}

func (s *activeSession) handleHello(_ context.Context, req *rpc.Request) (any, error) {
	p, err := decodeParams[rpc.HelloRequest](req)
	if err != nil {
		return nil, err
	}
	if p.ProtocolVersion != rpc.ProtocolVersion {
		return nil, fmt.Errorf("%w: client protocol %d != server protocol %d",
			rpc.ErrProtocolMismatch, p.ProtocolVersion, rpc.ProtocolVersion)
	}

	if len(p.Roots) > 0 {
		expanded := expandRequestedRoots(p.Roots)
		var newGuard *pathguard.Guard
		if s.handler.lockedRoots {
			newGuard, err = s.sharedGuard().RestrictToSubset(expanded)
		} else {
			newGuard, err = pathguard.New(expanded)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", rpc.ErrPermissionDenied, err)
		}

		s.handler.mu.RLock()
		newCfg := s.handler.baseCfg.Clone()
		s.handler.mu.RUnlock()
		newCfg.Roots = newGuard.Roots()

		newSvc := app.NewServices(&newCfg, s.handler.bus)

		s.mu.Lock()
		oldOwns, oldSvc := s.ownsServices, s.svc
		s.cfg = &newCfg
		s.svc = newSvc
		s.guard = newGuard
		s.ownsServices = true
		s.knownWorktrees = make(map[string][]string)
		s.mu.Unlock()

		if oldOwns && oldSvc != nil {
			oldSvc.Close()
		}
	}

	caps := []string{"watcher", "lfs", "askpass", "health", rpc.CapabilityBatchOps}
	useDeflate := slices.Contains(p.Capabilities, rpc.CapabilityDeflate)
	useSlimWire := slices.Contains(p.Capabilities, rpc.CapabilitySlimWire)
	s.conn.SetDeflate(useDeflate)
	s.slimWire.Store(useSlimWire)
	if useDeflate {
		caps = append(caps, rpc.CapabilityDeflate)
	}
	if useSlimWire {
		caps = append(caps, rpc.CapabilitySlimWire)
	}

	_, g, _ := s.current()
	return rpc.HelloResponse{
		ProtocolVersion: rpc.ProtocolVersion,
		ServerVersion:   s.handler.version,
		HostOS:          runtime.GOOS,
		HostArch:        runtime.GOARCH,
		PathSep:         string(os.PathSeparator),
		Hostname:        s.handler.serverName,
		DaemonManaged:   s.handler.daemonManaged,
		Capabilities:    caps,
		Roots:           g.Roots(),
	}, nil
}

func (s *activeSession) prepareDiffStream(req *rpc.Request, opts WireDiffOptions) (func(model.FileDiff), func(model.FileDiff) any) {
	if !s.slimWire.Load() {
		var publish func(model.FileDiff)
		if opts.StreamPreview {
			publish = func(preview model.FileDiff) {
				_ = req.EmitStream(StreamDiffPreview, preview)
			}
		}
		return publish, func(res model.FileDiff) any { return res }
	}

	var (
		mu           sync.Mutex
		sentImageOld bool
		sentImageNew bool
		sentTablePtr *model.TableDiff
	)
	var publish func(model.FileDiff)
	if opts.StreamPreview {
		publish = func(preview model.FileDiff) {
			preview.OldTokens = nil
			preview.NewTokens = nil
			if err := req.EmitStream(StreamDiffPreview, preview); err != nil {
				return
			}
			mu.Lock()
			if preview.Image != nil {
				if preview.Image.Old != nil && len(preview.Image.Old.Data) > 0 {
					sentImageOld = true
				}
				if preview.Image.New != nil && len(preview.Image.New.Data) > 0 {
					sentImageNew = true
				}
			}
			if preview.Table != nil {
				sentTablePtr = preview.Table
			}
			mu.Unlock()
		}
	}
	finalize := func(res model.FileDiff) any {
		oldTokenRows := len(res.OldTokens)
		newTokenRows := len(res.NewTokens)
		res.OldTokens = nil
		res.NewTokens = nil
		mu.Lock()
		imgOld, imgNew, tblPtr := sentImageOld, sentImageNew, sentTablePtr
		mu.Unlock()
		var omitImgOld, omitImgNew, omitTable bool
		if (imgOld || imgNew) && res.Image != nil {
			imgCopy := *res.Image
			if imgOld && imgCopy.Old != nil {
				oldCopy := *imgCopy.Old
				oldCopy.Data = nil
				imgCopy.Old = &oldCopy
				omitImgOld = true
			}
			if imgNew && imgCopy.New != nil {
				newCopy := *imgCopy.New
				newCopy.Data = nil
				imgCopy.New = &newCopy
				omitImgNew = true
			}
			res.Image = &imgCopy
		}
		if tblPtr != nil && res.Table == tblPtr {
			res.Table = nil
			omitTable = true
		}
		return SlimFileDiff{
			Diff:         &res,
			OmitImageOld: omitImgOld,
			OmitImageNew: omitImgNew,
			OmitTable:    omitTable,
			OldTokenRows: oldTokenRows,
			NewTokenRows: newTokenRows,
		}
	}
	return publish, finalize
}
