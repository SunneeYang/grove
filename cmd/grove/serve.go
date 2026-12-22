package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	groveapp "grove/internal/app"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

type rpcRequestIDKey struct{}

type commitListCacheKey struct {
	hostID    string
	target    string
	sortOrder model.CommitSortOrder
	limit     int
}

type commitListCacheEntry struct {
	commits []model.CommitItem
	hasMore bool
}

var groveSidecarVersion = buildinfo.Version

const (
	serveProtocolVersion = "1"
	maxRPCFrameBytes     = 64 << 20
	maxContentReadBytes  = 16 << 20

	rpcCodeParseError     = -32700
	rpcCodeInvalidRequest = -32600
	rpcCodeMethodNotFound = -32601
	rpcCodeInvalidParams  = -32602
	rpcCodeInternalError  = -32603
	rpcCodeServerError    = -32000
	rpcCodeCancelled      = -32800
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcResponseOut struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcNotificationOut struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcRequestOut struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// ImageSideDTO strips raw image bytes from JSON and exposes a session temp file path.
type ImageSideDTO struct {
	Path     string `json:"Path,omitempty"`
	Format   string `json:"Format,omitempty"`
	Width    int    `json:"Width"`
	Height   int    `json:"Height"`
	ByteSize int64  `json:"ByteSize"`
}

// ImageDiffDTO carries image diff metadata and session temp file paths with zero base64 data.
type ImageDiffDTO struct {
	Old            *ImageSideDTO `json:"Old,omitempty"`
	New            *ImageSideDTO `json:"New,omitempty"`
	OldPath        string        `json:"OldPath,omitempty"`
	NewPath        string        `json:"NewPath,omitempty"`
	DiffPNGPath    string        `json:"DiffPNGPath,omitempty"`
	ChangedPixels  int           `json:"ChangedPixels"`
	TotalPixels    int           `json:"TotalPixels"`
	ChangedPercent float64       `json:"ChangedPercent"`
	TooLarge       bool          `json:"TooLarge"`
	Error          string        `json:"Error,omitempty"`
}

// FileDiffDTO mirrors model.FileDiff while replacing raw Image bytes with temp file paths.
type FileDiffDTO struct {
	Kind         model.DiffKind           `json:"Kind"`
	Image        *ImageDiffDTO            `json:"Image,omitempty"`
	Table        *model.TableDiff         `json:"Table,omitempty"`
	Conflict     *model.ConflictDiff      `json:"Conflict,omitempty"`
	Path         string                   `json:"Path"`
	OldPath      string                   `json:"OldPath,omitempty"`
	Status       string                   `json:"Status,omitempty"`
	IsBinary     bool                     `json:"IsBinary"`
	Truncated    bool                     `json:"Truncated"`
	TooLarge     bool                     `json:"TooLarge"`
	FileBytes    int64                    `json:"FileBytes"`
	TotalLines   int                      `json:"TotalLines"`
	Hunks        []model.DiffHunk         `json:"Hunks,omitempty"`
	Raw          string                   `json:"Raw,omitempty"`
	Structure    *model.StructuralDiff    `json:"Structure,omitempty"`
	SemanticData *model.SemanticDataDiff  `json:"SemanticData,omitempty"`
	OldLines     []string                 `json:"OldLines,omitempty"`
	NewLines     []string                 `json:"NewLines,omitempty"`
	OldTokens    [][]model.HighlightToken `json:"OldTokens,omitempty"`
	NewTokens    [][]model.HighlightToken `json:"NewTokens,omitempty"`
}

type inFlightRequest struct {
	cancel context.CancelFunc
}

type serveServer struct {
	configPath   string
	tempMediaDir string
	stderr       io.Writer

	reader  *bufio.Reader
	writeMu sync.Mutex
	writer  *bufio.Writer

	configMu    sync.Mutex
	configSaver *groveapp.ConfigSaver

	stateMu   sync.RWMutex
	cfg       *config.Config
	svc       *groveapp.Services
	rawRunner *gitexec.Runner

	bus        *eventbus.Bus
	askPass    *gitexec.AskPassServer
	watcher    *workspace.RepoWatcher
	watchCoord *groveapp.WatcherCoordinator

	remoteMu            sync.Mutex
	remoteMgr           *remoteruntime.Manager
	remoteAuthDir       string
	bootstrapperFactory func() *ssh.Bootstrapper

	cacheMu          sync.Mutex
	cacheGen         uint64
	repoCache        *groveapp.WorktreeCache
	diffCache        *groveapp.DiffCache[FileDiffDTO]
	commitFilesCache *groveapp.CommitFilesCache
	tagCache         map[groveapp.RepoKey][]model.TagInfo
	commitListCache  map[commitListCacheKey]commitListCacheEntry
	worktreeOwners   map[groveapp.RepoKey]groveapp.RepoKey

	prefetchMu     sync.Mutex
	prefetchCancel context.CancelFunc
	prefetchWG     sync.WaitGroup

	inFlightMu sync.Mutex
	inFlight   map[string]*inFlightRequest
	reqWG      sync.WaitGroup
	shutdownWG sync.WaitGroup

	pendingMu         sync.Mutex
	pendingClientReqs map[string]chan rpcMessage
	nextServerReqID   atomic.Uint64

	batchMu      sync.Mutex
	batchCancels map[uint64]context.CancelFunc
	nextBatchID  atomic.Uint64

	shuttingDown atomic.Bool
	done         chan struct{}
	doneOnce     sync.Once
	closeOnce    sync.Once

	beforeDispatch func(ctx context.Context, method string) error // test hook; nil in production
}

func runServe(ctx context.Context, configPath string, stdin io.Reader, stdout, stderr io.Writer) error {
	srv, err := newServeServer(configPath, stdin, stdout, stderr)
	if err != nil {
		return err
	}
	return srv.serve(ctx)
}

func newServeServer(configPath string, stdin io.Reader, stdout, stderr io.Writer) (*serveServer, error) {
	if stderr == nil {
		stderr = io.Discard
	}
	resolvedPath, cfg, _, err := config.LoadInteractive(configPath)
	if err != nil {
		return nil, err
	}
	tempDir, err := os.MkdirTemp("", "grove-serve-media-*")
	if err != nil {
		return nil, fmt.Errorf("create temp media dir: %w", err)
	}

	bus := eventbus.New()
	s := &serveServer{
		configPath:        resolvedPath,
		tempMediaDir:      tempDir,
		stderr:            stderr,
		reader:            bufio.NewReaderSize(stdin, 64*1024),
		writer:            bufio.NewWriterSize(stdout, 64*1024),
		configSaver:       groveapp.NewConfigSaver(),
		cfg:               cfg,
		bus:               bus,
		repoCache:         &groveapp.WorktreeCache{},
		diffCache:         groveapp.NewDiffCache[FileDiffDTO](groveapp.DiffCacheMaxEntries, groveapp.DiffCacheMaxBytes),
		commitFilesCache:  &groveapp.CommitFilesCache{},
		tagCache:          make(map[groveapp.RepoKey][]model.TagInfo),
		commitListCache:   make(map[commitListCacheKey]commitListCacheEntry),
		worktreeOwners:    make(map[groveapp.RepoKey]groveapp.RepoKey),
		inFlight:          make(map[string]*inFlightRequest),
		pendingClientReqs: make(map[string]chan rpcMessage),
		batchCancels:      make(map[uint64]context.CancelFunc),
		done:              make(chan struct{}),
	}

	if ap, err := gitexec.NewAskPassServer(s.handleAskPassPrompt); err == nil && ap != nil {
		s.askPass = ap
	} else if err != nil {
		fmt.Fprintf(s.stderr, "grove serve: askpass disabled: %v\n", err)
	}

	s.svc = groveapp.NewServicesWithAskPass(cfg, bus, s.askPass)
	s.rawRunner = gitexec.NewRunnerWithOptions(max(cfg.ScanConcurrency, cfg.FetchConcurrency), groveapp.RunnerOptionsFor(cfg, s.askPass))

	if watcher, err := workspace.NewRepoWatcher(300*time.Millisecond, s.onRepoChanged); err == nil && watcher != nil {
		s.watcher = watcher
		s.watchCoord = groveapp.NewWatcherCoordinator(watcher, groveapp.WatcherEchoWindow)
	} else if err != nil {
		fmt.Fprintf(s.stderr, "grove serve: watcher disabled: %v\n", err)
	}

	return s, nil
}

func (s *serveServer) ensureRemoteManager() *remoteruntime.Manager {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	if s.remoteMgr != nil {
		return s.remoteMgr
	}
	svc, cfg, _ := s.snapshotState()
	s.remoteMgr = remoteruntime.NewManager(remoteruntime.Options{
		Config:              cfg,
		LocalServices:       svc,
		LocalBus:            s.bus,
		LocalWatcher:        s.watcher,
		ClientVersion:       groveSidecarVersion,
		AuthStoreDir:        s.remoteAuthDir,
		BootstrapperFactory: s.bootstrapperFactory,
		Callbacks: remoteruntime.Callbacks{
			OnHostsChanged: func(snapshots []remoteruntime.HostSnapshot) {
				if s.shuttingDown.Load() {
					return
				}
				_, cfg, _ := s.snapshotState()
				_ = s.sendNotification("remote/hostsChanged", map[string]any{
					"hosts": toHostSnapshotDTOs(snapshots, cfg),
				})
			},
			OnRepoChanged: func(hostID, repoPath string) {
				if s.shuttingDown.Load() || repoPath == "" {
					return
				}
				hid := remoteruntime.FormatHostIDOrLocal(hostID)
				s.invalidateHostRepoCaches(hid, repoPath)
				_ = s.sendNotification("repo/changed", map[string]string{
					"hostId": hid,
					"path":   repoPath,
				})
			},
			OnPeerServerChanged: func(status server.PeerHostStatus) {
				if s.shuttingDown.Load() {
					return
				}
				_ = s.sendNotification("remote/peerServerChanged", map[string]any{
					"status": toPeerHostStatusDTO(status),
				})
			},
			OnPersistAutoStart: s.persistHostAutoStart,
			AskPass:            s.handleRemoteAskPass,
			SSHConsent:         &serveSSHConsentPrompter{srv: s},
		},
	})
	return s.remoteMgr
}

func (s *serveServer) persistHostAutoStart(hostID string) {
	if s.shuttingDown.Load() || strings.TrimSpace(hostID) == "" {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	changed := false
	for i := range next.Hosts {
		if next.Hosts[i].ID == hostID {
			if !next.Hosts[i].AllowAutoStart {
				next.Hosts[i].AllowAutoStart = true
				changed = true
			}
			break
		}
	}
	if !changed {
		return
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		fmt.Fprintf(s.stderr, "grove serve: persist allow_auto_start for %s: %v\n", hostID, err)
		return
	}
	s.stateMu.Lock()
	s.cfg = &next
	s.stateMu.Unlock()
}

func (s *serveServer) servicesForHost(hostID string) (*groveapp.Services, string, error) {
	hid := remoteruntime.FormatHostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		svc, _, _ := s.snapshotState()
		return svc, hid, nil
	}
	rm := s.ensureRemoteManager()
	svc := rm.ServicesForHost(hid)
	if svc == nil {
		return nil, hid, fmt.Errorf("remote host %q is not connected", hid)
	}
	return svc, hid, nil
}

func (s *serveServer) serve(ctx context.Context) error {
	serverCtx, serverCancel := context.WithCancel(ctx)
	s.ensureRemoteManager().Start(serverCtx)
	defer func() {
		serverCancel()
		s.signalDone()
		s.cancelPrefetch()
		s.cancelAllInFlight()
		s.cancelAllBatches()
		s.reqWG.Wait()
		s.prefetchWG.Wait()
		s.shutdownWG.Wait()
		s.closeResources()
	}()

	for {
		if serverCtx.Err() != nil {
			return nil
		}
		frame, err := readRPCFrame(s.reader)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || serverCtx.Err() != nil {
				return nil
			}
			// Malformed framing breaks stream alignment; log to stderr and stop cleanly.
			fmt.Fprintf(s.stderr, "grove serve: read frame: %v\n", err)
			return nil
		}

		var msg rpcMessage
		if err := json.Unmarshal(frame, &msg); err != nil {
			_ = s.sendError(json.RawMessage("null"), rpcCodeParseError, "invalid JSON payload", nil)
			continue
		}

		if msg.Method == "" {
			if hasRPCID(msg.ID) {
				s.deliverClientResponse(msg)
			} else {
				_ = s.sendError(json.RawMessage("null"), rpcCodeInvalidRequest, "missing method", nil)
			}
			continue
		}

		if !hasRPCID(msg.ID) {
			if s.handleNotification(msg) {
				return nil
			}
			continue
		}

		if msg.JSONRPC != "" && msg.JSONRPC != "2.0" {
			_ = s.sendError(msg.ID, rpcCodeInvalidRequest, "unsupported jsonrpc version", nil)
			continue
		}

		if msg.Method == "shutdown" {
			s.shutdownWG.Add(1)
			go func(id json.RawMessage) {
				defer s.shutdownWG.Done()
				s.handleShutdown(id)
			}(msg.ID)
			continue
		}

		if s.shuttingDown.Load() {
			_ = s.sendError(msg.ID, rpcCodeInvalidRequest, "server is shutting down", nil)
			continue
		}

		idKey, ok := canonicalRPCID(msg.ID)
		if !ok {
			_ = s.sendError(msg.ID, rpcCodeInvalidRequest, "invalid request id", nil)
			continue
		}

		reqCtx, reqCancel := context.WithCancel(serverCtx)
		entry := &inFlightRequest{cancel: reqCancel}
		s.inFlightMu.Lock()
		if prev, exists := s.inFlight[idKey]; exists {
			prev.cancel()
		}
		s.inFlight[idKey] = entry
		s.inFlightMu.Unlock()

		s.reqWG.Add(1)
		go func(m rpcMessage, key string, rctx context.Context, req *inFlightRequest) {
			defer s.reqWG.Done()
			defer func() {
				req.cancel()
				s.inFlightMu.Lock()
				if s.inFlight[key] == req {
					delete(s.inFlight, key)
				}
				s.inFlightMu.Unlock()
			}()
			s.handleRequest(rctx, m)
		}(msg, idKey, reqCtx, entry)
	}
}

func (s *serveServer) handleNotification(msg rpcMessage) (shouldExit bool) {
	switch msg.Method {
	case "$/cancelRequest":
		var params struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(msg.Params, &params); err == nil {
			if key, ok := canonicalRPCID(params.ID); ok {
				s.inFlightMu.Lock()
				req := s.inFlight[key]
				s.inFlightMu.Unlock()
				if req != nil {
					req.cancel()
				}
			}
		}
	case "exit":
		return true
	}
	return false
}

func (s *serveServer) handleRequest(ctx context.Context, msg rpcMessage) {
	if reqID := rpcIDString(msg.ID); reqID != "" {
		ctx = context.WithValue(ctx, rpcRequestIDKey{}, reqID)
	}
	result, err := s.dispatch(ctx, msg.Method, msg.Params)
	if err != nil {
		var rErr *rpcError
		if errors.As(err, &rErr) {
			_ = s.sendError(msg.ID, rErr.Code, rErr.Message, rErr.Data)
			return
		}
		if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
			_ = s.sendError(msg.ID, rpcCodeCancelled, "request cancelled", nil)
			return
		}
		diag := groveapp.DiagnoseGitError(err)
		var errData any
		if diag.Kind != "" || diag.Hint != "" || len(diag.Actions) > 0 {
			errData = map[string]any{"diagnosis": diag}
		}
		_ = s.sendError(msg.ID, rpcCodeServerError, err.Error(), errData)
		return
	}
	_ = s.sendResult(msg.ID, result)
}

func (s *serveServer) handleShutdown(id json.RawMessage) {
	s.shuttingDown.Store(true)
	s.signalDone()
	s.cancelPrefetch()
	s.cancelAllInFlight()
	s.cancelAllBatches()
	s.reqWG.Wait()
	s.prefetchWG.Wait()
	s.closeResources()
	_ = s.sendResult(id, map[string]any{})
}

func (s *serveServer) signalDone() {
	s.doneOnce.Do(func() {
		close(s.done)
	})
}

func (s *serveServer) cancelAllInFlight() {
	s.inFlightMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.inFlight))
	for _, req := range s.inFlight {
		cancels = append(cancels, req.cancel)
	}
	s.inFlightMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (s *serveServer) registerBatchCancel(cancel context.CancelFunc) uint64 {
	id := s.nextBatchID.Add(1)
	s.batchMu.Lock()
	s.batchCancels[id] = cancel
	s.batchMu.Unlock()
	return id
}

func (s *serveServer) unregisterBatchCancel(id uint64) {
	s.batchMu.Lock()
	delete(s.batchCancels, id)
	s.batchMu.Unlock()
}

func (s *serveServer) cancelAllBatches() bool {
	s.batchMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.batchCancels))
	for _, cancel := range s.batchCancels {
		cancels = append(cancels, cancel)
	}
	s.batchMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels) > 0
}

func (s *serveServer) closeResources() {
	s.closeOnce.Do(func() {
		s.remoteMu.Lock()
		rm := s.remoteMgr
		s.remoteMgr = nil
		s.remoteMu.Unlock()
		if rm != nil {
			rm.Close()
		}
		if s.watchCoord != nil {
			s.watchCoord.Close()
		}
		if s.askPass != nil {
			_ = s.askPass.Close()
		}
		s.stateMu.Lock()
		svc := s.svc
		raw := s.rawRunner
		s.stateMu.Unlock()
		if svc != nil {
			svc.Close()
		}
		if raw != nil {
			raw.Close()
		}
		if s.tempMediaDir != "" {
			_ = os.RemoveAll(s.tempMediaDir)
		}
	})
}

func (s *serveServer) snapshotState() (*groveapp.Services, *config.Config, *gitexec.Runner) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.svc, s.cfg, s.rawRunner
}

func (s *serveServer) applyConfigLocked(next *config.Config) {
	s.stateMu.Lock()
	oldSvc := s.svc
	oldCfg := s.cfg
	oldRaw := s.rawRunner
	nextSvc, changes := groveapp.RebuildServices(oldSvc, oldCfg, next, s.bus)
	nextRaw := oldRaw
	if changes.Git || changes.Concurrency || oldRaw == nil {
		nextRaw = gitexec.NewRunnerWithOptions(max(next.ScanConcurrency, next.FetchConcurrency), groveapp.RunnerOptionsFor(next, s.askPass))
	}
	s.cfg = next
	s.svc = nextSvc
	s.rawRunner = nextRaw
	s.stateMu.Unlock()

	if oldSvc != nil {
		oldSvc.CloseReplaced(nextSvc)
	}
	if oldRaw != nil && oldRaw != nextRaw {
		oldRaw.Close()
	}

	s.cacheMu.Lock()
	if s.diffCache != nil && next != nil {
		s.diffCache.SyncLimits(next.Diff)
	}
	s.cacheMu.Unlock()
	if changes.Git {
		s.invalidateHostRepoCaches("", "")
	}
	s.remoteMu.Lock()
	rm := s.remoteMgr
	s.remoteMu.Unlock()
	if rm != nil {
		rm.SetLocalServices(nextSvc, next)
		rm.SyncConfig(next)
	}
}

func cleanCachePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	return cleaned
}

func cleanHostCachePath(hostID, p string) string {
	if remoteruntime.FormatHostIDOrLocal(hostID) == groveapp.LocalHostID {
		return cleanCachePath(p)
	}
	return strings.TrimSpace(p)
}

func makeRepoKey(hostID, p string) groveapp.RepoKey {
	hid := remoteruntime.FormatHostIDOrLocal(hostID)
	return groveapp.RepoKey{HostID: hid, Path: cleanHostCachePath(hid, p)}
}

func (s *serveServer) cancelPrefetch() {
	s.prefetchMu.Lock()
	cancel := s.prefetchCancel
	s.prefetchCancel = nil
	s.prefetchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *serveServer) invalidateRepoCaches(repoPaths ...string) {
	s.invalidateHostRepoCaches(groveapp.LocalHostID, repoPaths...)
}

func (s *serveServer) invalidateHostRepoCaches(hostID string, repoPaths ...string) {
	if len(repoPaths) == 0 {
		return
	}
	s.cancelPrefetch()

	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	s.cacheGen++
	if s.diffCache != nil {
		s.diffCache.Clear()
	}
	if s.commitFilesCache != nil {
		s.commitFilesCache.Clear()
	}

	clearHost := false
	hid := remoteruntime.FormatHostIDOrLocal(hostID)
	targets := make(map[groveapp.RepoKey]struct{}, len(repoPaths))
	for _, raw := range repoPaths {
		if strings.TrimSpace(raw) == "" {
			clearHost = true
			break
		}
		key := makeRepoKey(hid, raw)
		if key.Path != "" {
			targets[key] = struct{}{}
		}
	}
	if clearHost {
		if strings.TrimSpace(hostID) == "" {
			if s.repoCache != nil {
				s.repoCache.Clear()
			}
			clear(s.tagCache)
			clear(s.commitListCache)
			clear(s.worktreeOwners)
			return
		}
		if s.repoCache != nil {
			s.repoCache.InvalidateHost(hid)
		}
		for k := range s.tagCache {
			if k.HostID == hid {
				delete(s.tagCache, k)
			}
		}
		for k := range s.commitListCache {
			if k.hostID == hid {
				delete(s.commitListCache, k)
			}
		}
		for wt, owner := range s.worktreeOwners {
			if wt.HostID == hid || owner.HostID == hid {
				delete(s.worktreeOwners, wt)
			}
		}
		return
	}

	// Expand targets to include linked worktrees and their shared parent repo on the same host.
	for key := range targets {
		if owner, ok := s.worktreeOwners[key]; ok && owner.Path != "" {
			targets[owner] = struct{}{}
		}
	}
	for wt, owner := range s.worktreeOwners {
		if _, ok := targets[owner]; ok {
			targets[wt] = struct{}{}
		}
	}

	for key := range targets {
		if s.repoCache != nil {
			s.repoCache.InvalidateRepoKey(key)
		}
		delete(s.tagCache, key)
	}
	for ck := range s.commitListCache {
		if _, ok := targets[groveapp.RepoKey{HostID: ck.hostID, Path: ck.target}]; ok {
			delete(s.commitListCache, ck)
		}
	}
}

func (s *serveServer) putDiffCache(key groveapp.DiffCacheKey, d model.FileDiff, dto FileDiffDTO, fullFile bool, gen uint64) {
	cached := d
	if !fullFile {
		cached.Raw = ""
		cached.OldLines = nil
		cached.NewLines = nil
		cached.OldTokens = nil
		cached.NewTokens = nil
	}
	s.cacheMu.Lock()
	if s.cacheGen == gen && s.diffCache != nil {
		s.diffCache.Put(key, &cached, dto)
	}
	s.cacheMu.Unlock()
}

func (s *serveServer) onRepoChanged(repoPath string) {
	if s.shuttingDown.Load() || repoPath == "" {
		return
	}
	if s.watchCoord != nil && s.watchCoord.IsSuppressed(repoPath) {
		return
	}
	s.invalidateHostRepoCaches(groveapp.LocalHostID, repoPath)
	_ = s.sendNotification("watcher.repoChanged", map[string]string{
		"hostId": groveapp.LocalHostID,
		"path":   repoPath,
	})
}

func (s *serveServer) callClient(ctx context.Context, idPrefix, method string, params any) (json.RawMessage, error) {
	if s.shuttingDown.Load() {
		return nil, context.Canceled
	}
	id := fmt.Sprintf("%s-%d", idPrefix, s.nextServerReqID.Add(1))
	key := "s:" + id
	ch := make(chan rpcMessage, 1)

	s.pendingMu.Lock()
	s.pendingClientReqs[key] = ch
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.pendingClientReqs, key)
		s.pendingMu.Unlock()
	}()

	if err := s.sendServerRequest(id, method, params); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("%s error: %s", method, resp.Error.Message)
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, context.Canceled
	}
}

func (s *serveServer) handleAskPassPrompt(ctx context.Context, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	return s.handleRemoteAskPass(ctx, "", "", "", req)
}

func (s *serveServer) handleRemoteAskPass(ctx context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	params := map[string]any{
		"prompt": req.Prompt,
		"secret": req.IsSecret,
		"kind":   string(req.Kind),
	}
	if hostID != "" {
		params["hostId"] = hostID
	}
	if hostName != "" {
		params["hostName"] = hostName
	}
	if hostAction != "" {
		params["hostAction"] = hostAction
	}
	raw, err := s.callClient(ctx, "askpass", "askpass.prompt", params)
	if err != nil {
		return gitexec.AskPassResponse{Cancelled: true}, err
	}
	var out struct {
		Value     string `json:"value"`
		Cancelled bool   `json:"cancelled"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return gitexec.AskPassResponse{Cancelled: true}, fmt.Errorf("decode askpass response: %w", err)
	}
	return gitexec.AskPassResponse{Value: out.Value, Cancelled: out.Cancelled}, nil
}

type serveSSHConsentPrompter struct {
	srv *serveServer
}

func (p *serveSSHConsentPrompter) ConfirmUpload(ctx context.Context, req ssh.UploadConsentRequest) (bool, error) {
	raw, err := p.srv.callClient(ctx, "ssh-consent", "ssh.consentPrompt", map[string]any{
		"kind":          "upload",
		"hostId":        req.HostID,
		"hostName":      req.HostName,
		"sshTarget":     req.SSHTarget,
		"arch":          req.Arch,
		"oldVersion":    req.OldVersion,
		"newVersion":    req.NewVersion,
		"source":        req.Source,
		"destination":   req.Destination,
		"manualCommand": req.ManualCommand,
	})
	if err != nil {
		return false, err
	}
	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, nil
	}
	return out.Allowed, nil
}

func (p *serveSSHConsentPrompter) ConfirmStart(ctx context.Context, req ssh.StartConsentRequest) (ssh.StartConsentDecision, error) {
	raw, err := p.srv.callClient(ctx, "ssh-consent", "ssh.consentPrompt", map[string]any{
		"kind":            "start",
		"hostId":          req.HostID,
		"hostName":        req.HostName,
		"sshTarget":       req.SSHTarget,
		"version":         req.Version,
		"command":         req.Command,
		"lifecycle":       req.Lifecycle,
		"useDaemonBridge": req.UseDaemonBridge,
		"socketPath":      req.SocketPath,
	})
	if err != nil {
		return ssh.StartConsentDecision{}, err
	}
	var out struct {
		Allowed  bool `json:"allowed"`
		Remember bool `json:"remember"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ssh.StartConsentDecision{}, nil
	}
	return ssh.StartConsentDecision{
		Allowed:  out.Allowed,
		Remember: out.Allowed && out.Remember,
	}, nil
}

func (p *serveSSHConsentPrompter) ConfirmUpgrade(ctx context.Context, req ssh.UpgradeConsentRequest) (ssh.UpgradeDecision, error) {
	raw, err := p.srv.callClient(ctx, "ssh-consent", "ssh.consentPrompt", map[string]any{
		"kind":                "upgrade",
		"hostId":              req.HostID,
		"hostName":            req.HostName,
		"sshTarget":           req.SSHTarget,
		"arch":                req.Arch,
		"oldVersion":          req.OldVersion,
		"newVersion":          req.NewVersion,
		"daemonRunning":       req.DaemonRunning,
		"daemonManaged":       req.DaemonManaged,
		"canRestartDaemon":    req.CanRestartDaemon,
		"bypassSystemdDaemon": req.BypassSystemdDaemon,
		"source":              req.Source,
		"destination":         req.Destination,
	})
	if err != nil {
		return ssh.UpgradeDecisionCancel, err
	}
	var out struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ssh.UpgradeDecisionCancel, nil
	}
	switch ssh.UpgradeDecision(out.Decision) {
	case ssh.UpgradeDecisionUpgradeRestart,
		ssh.UpgradeDecisionContinueOld,
		ssh.UpgradeDecisionBypassSystemd,
		ssh.UpgradeDecisionCancel:
		return ssh.UpgradeDecision(out.Decision), nil
	default:
		return ssh.UpgradeDecisionCancel, nil
	}
}

func (s *serveServer) deliverClientResponse(msg rpcMessage) {
	key, ok := canonicalRPCID(msg.ID)
	if !ok {
		return
	}
	s.pendingMu.Lock()
	ch := s.pendingClientReqs[key]
	s.pendingMu.Unlock()
	if ch != nil {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (s *serveServer) sendResult(id json.RawMessage, result any) error {
	if result == nil {
		result = map[string]any{}
	}
	return s.writeJSON(rpcResponseOut{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *serveServer) sendError(id json.RawMessage, code int, message string, data any) error {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return s.writeJSON(rpcResponseOut{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message, Data: data},
	})
}

func (s *serveServer) sendNotification(method string, params any) error {
	return s.writeJSON(rpcNotificationOut{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *serveServer) sendServerRequest(id, method string, params any) error {
	return s.writeJSON(rpcRequestOut{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
}

func (s *serveServer) writeJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := fmt.Fprintf(s.writer, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		return err
	}
	if _, err := s.writer.Write(payload); err != nil {
		return err
	}
	return s.writer.Flush()
}

func readRPCFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	sawHeader := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && !sawHeader && line == "" {
				return nil, io.EOF
			}
			if errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if !sawHeader {
				continue
			}
			break
		}
		sawHeader = true
		name, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			return nil, fmt.Errorf("malformed header %q", trimmed)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 || n > maxRPCFrameBytes {
				return nil, fmt.Errorf("invalid Content-Length %q", strings.TrimSpace(value))
			}
			contentLength = n
		}
	}
	if contentLength < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func hasRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func canonicalRPCID(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", false
	}
	switch id := v.(type) {
	case string:
		return "s:" + id, true
	case json.Number:
		return "n:" + id.String(), true
	default:
		return "", false
	}
}

func rpcIDString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return ""
	}
	switch id := v.(type) {
	case string:
		return id
	case json.Number:
		return id.String()
	default:
		return ""
	}
}

func (s *serveServer) toFileDiffDTO(d model.FileDiff, fullFile bool) (FileDiffDTO, error) {
	dto := FileDiffDTO{
		Kind:         d.Kind,
		Table:        d.Table,
		Conflict:     d.Conflict,
		Path:         d.Path,
		OldPath:      d.OldPath,
		Status:       d.Status,
		IsBinary:     d.IsBinary,
		Truncated:    d.Truncated,
		TooLarge:     d.TooLarge,
		FileBytes:    d.FileBytes,
		TotalLines:   d.TotalLines,
		Hunks:        d.Hunks,
		Structure:    d.Structure,
		SemanticData: d.SemanticData,
	}
	if fullFile {
		dto.Raw = d.Raw
		dto.OldLines = d.OldLines
		dto.NewLines = d.NewLines
		dto.OldTokens = d.OldTokens
		dto.NewTokens = d.NewTokens
	}
	if d.Image == nil {
		return dto, nil
	}
	imgDTO := &ImageDiffDTO{
		ChangedPixels:  d.Image.ChangedPixels,
		TotalPixels:    d.Image.TotalPixels,
		ChangedPercent: d.Image.ChangedPercent,
		TooLarge:       d.Image.TooLarge,
		Error:          d.Image.Error,
	}
	if d.Image.Old != nil {
		side, err := s.toImageSideDTO(d.Image.Old, d.OldPath, d.Path)
		if err != nil {
			return FileDiffDTO{}, err
		}
		imgDTO.Old = side
		imgDTO.OldPath = side.Path
	}
	if d.Image.New != nil {
		side, err := s.toImageSideDTO(d.Image.New, d.Path, d.OldPath)
		if err != nil {
			return FileDiffDTO{}, err
		}
		imgDTO.New = side
		imgDTO.NewPath = side.Path
	}
	if len(d.Image.DiffPNG) > 0 {
		p, err := s.writeMediaFile(d.Image.DiffPNG, ".png")
		if err != nil {
			return FileDiffDTO{}, err
		}
		imgDTO.DiffPNGPath = p
	}
	dto.Image = imgDTO
	return dto, nil
}

func (s *serveServer) toImageSideDTO(side *model.ImageSide, primaryPath, fallbackPath string) (*ImageSideDTO, error) {
	out := &ImageSideDTO{
		Format:   side.Format,
		Width:    side.Width,
		Height:   side.Height,
		ByteSize: side.ByteSize,
	}
	if len(side.Data) > 0 {
		ext := mediaExtension(side.Format, primaryPath, fallbackPath)
		p, err := s.writeMediaFile(side.Data, ext)
		if err != nil {
			return nil, err
		}
		out.Path = p
	}
	return out, nil
}

func mediaExtension(format, primaryPath, fallbackPath string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "png":
		return ".png"
	case "jpeg", "jpg":
		return ".jpg"
	case "webp":
		return ".webp"
	case "gif":
		return ".gif"
	case "bmp":
		return ".bmp"
	case "svg":
		return ".svg"
	}
	for _, p := range []string{primaryPath, fallbackPath} {
		ext := strings.ToLower(filepath.Ext(p))
		if len(ext) > 1 && len(ext) <= 8 {
			valid := true
			for _, r := range ext[1:] {
				if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
					valid = false
					break
				}
			}
			if valid {
				return ext
			}
		}
	}
	return ".bin"
}

func (s *serveServer) writeMediaFile(data []byte, ext string) (string, error) {
	if s.tempMediaDir == "" {
		return "", errors.New("temp media directory is not available")
	}
	sum := sha256.Sum256(data)
	dst := filepath.Join(s.tempMediaDir, hex.EncodeToString(sum[:16])+ext)
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	tmp, err := os.CreateTemp(s.tempMediaDir, "media-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp media file: %w", err)
	}
	tmpPath := tmp.Name()
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		// Concurrent writer may have won the rename on Windows.
		if _, statErr := os.Stat(dst); statErr == nil {
			return dst, nil
		}
		return "", err
	}
	return dst, nil
}
