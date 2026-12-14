// Package client provides RPC proxies implementing all 10 app.*Service interfaces
// over a multiplexed *rpc.Conn with causal AskPass guarding, heartbeats, and reconnect backoff.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

const (
	DefaultHelloTimeout      = 10 * time.Second
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultHeartbeatTimeout  = 5 * time.Second
	maxHeartbeatGraceSkips   = 3
)

// ErrRemoteUnsupported is returned locally when a local-only operation (such as launching
// external desktop applications) is invoked on a remote host.
var ErrRemoteUnsupported = errors.New("operation is not supported on a remote host")

// AskPassHandler handles reverse AskPass credential prompts causally bound to an active
// user-initiated remote network Git RPC.
type AskPassHandler func(ctx context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error)

// ClientOptions configures a remote RPC client session.
type ClientOptions struct {
	HostID               string
	HostName             string
	HostKind             app.HostKind
	Address              string
	ClientVersion        string
	ClientName           string
	Roots                []string
	TargetHostID         string
	EnableRelayDiscovery bool
	RelayParentID        string
	RelayParentName      string
	Bus                  *eventbus.Bus
	OnWatcherChange      func(repoPath string)
	OnRelayHostsChanged  func(hosts []rpc.RelayHostInfo)
	OnDisconnect         func(err error)
	AskPass              AskPassHandler
	HelloTimeout         time.Duration
	HeartbeatInterval    time.Duration
	HeartbeatTimeout     time.Duration
}

// Session manages the lifecycle, metadata, heartbeat, and event routing of a remote RPC connection.
type Session struct {
	conn  *rpc.Conn
	meta  app.HostMeta
	hello rpc.HelloResponse
	bus   *eventbus.Bus

	ctx                 context.Context
	cancel              context.CancelFunc
	done                chan struct{}
	intentionallyClosed atomic.Bool
	disconnectOnce      sync.Once
	onDisconnect        func(err error)

	errMu sync.Mutex
	err   error

	relayMu        sync.Mutex
	latestRelay    []rpc.RelayHostInfo
	hasRelayUpdate bool
	relayServerSeq uint64
	relayLocalSeq  uint64
	onRelayHosts   func(uint64, []rpc.RelayHostInfo)
}

// NewServices performs the session.Hello handshake over conn, wires all 10 app.*Service
// RPC proxies, installs the causal AskPass guard, routes remote events & watcher notifications,
// and starts the 15s heartbeat loop.
func NewServices(conn *rpc.Conn, opts ClientOptions) (*Session, *app.Services, error) {
	if conn == nil {
		return nil, nil, errors.New("rpc conn is nil")
	}
	bus := opts.Bus
	if bus == nil {
		bus = eventbus.New()
	}
	clientVer := opts.ClientVersion
	if clientVer == "" {
		clientVer = server.DefaultVersion
	}
	clientName := opts.ClientName
	if clientName == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			clientName = h
		} else {
			clientName = "grove-client"
		}
	}
	helloTimeout := opts.HelloTimeout
	if helloTimeout <= 0 {
		helloTimeout = DefaultHelloTimeout
	}
	hbInterval := opts.HeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = DefaultHeartbeatInterval
	}
	hbTimeout := opts.HeartbeatTimeout
	if hbTimeout <= 0 {
		hbTimeout = DefaultHeartbeatTimeout
	}

	ctx, cancel := context.WithCancel(context.Background())
	sess := &Session{
		conn:         conn,
		bus:          bus,
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		onDisconnect: opts.OnDisconnect,
	}

	wsProxy := &WorkspaceProxy{conn: conn, sessionCtx: ctx}

	// Causal AskPass guard: strictly allow reverse prompts ONLY when ParentRequestID
	// matches an in-flight user-initiated network Git RPC on this connection.
	conn.Handle(rpc.MethodAskPassPrompt, func(reqCtx context.Context, req *rpc.Request) (any, error) {
		var p rpc.AskPassPromptRequest
		if len(req.Params) > 0 && string(req.Params) != "null" {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return nil, fmt.Errorf("%w: invalid askpass prompt payload", rpc.ErrPermissionDenied)
			}
		}
		method, callCtx, active := conn.ActiveCall(p.ParentRequestID)
		if !active {
			return nil, fmt.Errorf("%w: unsolicited askpass prompt (parent_request_id=%d not in flight)",
				rpc.ErrPermissionDenied, p.ParentRequestID)
		}
		action, allowed := server.NetworkOpAction(method)
		if !allowed {
			return nil, fmt.Errorf("%w: askpass prompt disallowed for method %q",
				rpc.ErrPermissionDenied, method)
		}
		if p.HostAction != "" && p.HostAction != action {
			return nil, fmt.Errorf("%w: askpass action mismatch", rpc.ErrPermissionDenied)
		}
		askReq := gitexec.AskPassRequest{
			Prompt:   p.Prompt,
			Kind:     p.Kind,
			IsSecret: p.IsSecret,
		}
		var (
			resp gitexec.AskPassResponse
			err  error
		)
		if override := rpc.AskPassFuncFromContext(callCtx); override != nil {
			resp, err = override(reqCtx, action, askReq)
		} else if gitexec.IsNoAskPass(callCtx) || opts.AskPass == nil {
			return rpc.AskPassPromptResponse{Cancelled: true}, nil
		} else {
			resp, err = opts.AskPass(reqCtx, action, askReq)
		}
		if err != nil {
			return nil, err
		}
		if current, _, ok := conn.ActiveCall(p.ParentRequestID); !ok || current != method || resp.Cancelled {
			return rpc.AskPassPromptResponse{Cancelled: true}, nil
		}
		return rpc.AskPassPromptResponse{
			Value:     resp.Value,
			Cancelled: resp.Cancelled,
		}, nil
	})

	// Route server-pushed events to local bus and watcher notifications to callback.
	conn.OnEvent(func(topic string, payload json.RawMessage) {
		switch topic {
		case rpc.TopicEvent:
			var wireEv rpc.WireEvent
			if err := json.Unmarshal(payload, &wireEv); err != nil {
				return
			}
			ev := wireEv.Decode()
			if ev.Type == model.EventRepoUpdated && ev.Repo != nil {
				wsProxy.upsertCached(*ev.Repo)
			}
			bus.Publish(ev)
		case rpc.TopicWatcher:
			var we server.WatcherEvent
			if err := json.Unmarshal(payload, &we); err != nil || we.RepoPath == "" {
				return
			}
			if opts.OnWatcherChange != nil {
				opts.OnWatcherChange(we.RepoPath)
			}
		case rpc.TopicRelayHosts:
			var re rpc.RelayHostsEvent
			if err := json.Unmarshal(payload, &re); err != nil {
				return
			}
			hostsCopy := slices.Clone(re.Hosts)
			sess.relayMu.Lock()
			if re.Seq != 0 && re.Seq <= sess.relayServerSeq {
				sess.relayMu.Unlock()
				return
			}
			if re.Seq > sess.relayServerSeq {
				sess.relayServerSeq = re.Seq
			}
			sess.relayLocalSeq++
			seq := sess.relayLocalSeq
			sess.latestRelay = hostsCopy
			sess.hasRelayUpdate = true
			fn := sess.onRelayHosts
			sess.relayMu.Unlock()
			if fn != nil {
				fn(seq, slices.Clone(hostsCopy))
			} else if opts.OnRelayHostsChanged != nil {
				opts.OnRelayHostsChanged(slices.Clone(hostsCopy))
			}
		}
	})

	wantTarget := strings.TrimSpace(opts.TargetHostID)
	caps := []string{rpc.CapabilityDeflate, rpc.CapabilitySlimWire}
	if opts.EnableRelayDiscovery && wantTarget == "" {
		caps = append(caps, rpc.CapabilityRelay)
	}
	helloCtx, helloCancel := context.WithTimeout(ctx, helloTimeout)
	var hello rpc.HelloResponse
	err := conn.Call(helloCtx, rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   clientVer,
		ClientName:      clientName,
		Capabilities:    caps,
		Roots:           opts.Roots,
		TargetHostID:    wantTarget,
	}, &hello)
	helloCancel()
	if err != nil {
		cancel()
		close(sess.done)
		return nil, nil, fmt.Errorf("session hello: %w", err)
	}
	if hello.ProtocolVersion != rpc.ProtocolVersion {
		cancel()
		close(sess.done)
		return nil, nil, fmt.Errorf("%w: server protocol %d != client protocol %d",
			rpc.ErrProtocolMismatch, hello.ProtocolVersion, rpc.ProtocolVersion)
	}
	if wantTarget != "" && strings.TrimSpace(hello.TargetHostID) != wantTarget {
		cancel()
		close(sess.done)
		return nil, nil, fmt.Errorf("%w: server did not confirm relay target %q (got %q)",
			rpc.ErrPermissionDenied, wantTarget, hello.TargetHostID)
	}
	if slices.Contains(hello.Capabilities, rpc.CapabilityDeflate) {
		conn.SetDeflate(true)
	}
	slimWire := slices.Contains(hello.Capabilities, rpc.CapabilitySlimWire)
	var (
		hlOnce sync.Once
		hl     *highlight.Highlighter
	)
	getHighlighter := func() *highlight.Highlighter {
		hlOnce.Do(func() { hl = highlight.NewDefault() })
		return hl
	}

	hostName := opts.HostName
	if hostName == "" {
		hostName = hello.Hostname
	}
	sess.hello = hello
	sess.relayMu.Lock()
	if !sess.hasRelayUpdate || (hello.RelayHostsSeq > 0 && hello.RelayHostsSeq >= sess.relayServerSeq) {
		if hello.RelayHostsSeq > sess.relayServerSeq {
			sess.relayServerSeq = hello.RelayHostsSeq
		}
		sess.latestRelay = slices.Clone(hello.RelayHosts)
		sess.hasRelayUpdate = true
		sess.relayLocalSeq++
	}
	sess.relayMu.Unlock()
	sess.meta = app.HostMeta{
		ID:              opts.HostID,
		Name:            hostName,
		Kind:            opts.HostKind,
		OS:              hello.HostOS,
		Arch:            hello.HostArch,
		PathSep:         hello.PathSep,
		Version:         hello.ServerVersion,
		ProtocolVersion: hello.ProtocolVersion,
		DaemonManaged:   hello.DaemonManaged,
		Address:         opts.Address,
		RelayParentID:   opts.RelayParentID,
		RelayParentName: opts.RelayParentName,
	}

	go sess.heartbeatLoop(hbInterval, hbTimeout)

	services := &app.Services{
		Workspace: wsProxy,
		External:  wsProxy,
		Worktree:  &WorktreeProxy{conn: conn},
		Diff:      &DiffProxy{conn: conn, slimWire: slimWire, getHighlighter: getHighlighter},
		History:   &HistoryProxy{conn: conn, slimWire: slimWire, getHighlighter: getHighlighter},
		Health:    &HealthProxy{conn: conn},
		Stash:     &StashProxy{conn: conn, slimWire: slimWire, getHighlighter: getHighlighter},
		Branch:    &BranchProxy{conn: conn, batchOps: slices.Contains(hello.Capabilities, rpc.CapabilityBatchOps)},
		GitFlow:   &GitFlowProxy{conn: conn},
		LFS:       &LFSProxy{conn: conn},
		Auth:      &AuthProxy{conn: conn},

		ScanConcurrency: config.Default().ScanConcurrency,
		RemoteToolchain: sess.Toolchain,
		CloseFunc: func() {
			_ = sess.Close()
		},
	}

	return sess, services, nil
}

func (s *Session) heartbeatLoop(interval, timeout time.Duration) {
	defer close(s.done)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	graceSkips := 0
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.conn.Done():
			err := s.conn.Err()
			if err == nil {
				err = rpc.ErrConnClosed
			}
			s.recordAndNotifyDisconnect(err)
			return
		case <-ticker.C:
			pingStart := time.Now()
			pingCtx, cancel := context.WithTimeout(s.ctx, timeout)
			err := s.conn.Call(pingCtx, rpc.MethodSessionPing, nil, nil)
			cancel()
			if err != nil {
				if s.ctx.Err() != nil {
					return
				}
				// Allow bounded grace skips while inbound bytes are actively arriving over a slow link.
				if errors.Is(err, context.DeadlineExceeded) && s.conn.LastReadAt().After(pingStart) && graceSkips < maxHeartbeatGraceSkips {
					graceSkips++
					continue
				}
				_ = s.conn.Close()
				s.recordAndNotifyDisconnect(err)
				return
			}
			graceSkips = 0
		}
	}
}

func (s *Session) recordAndNotifyDisconnect(err error) {
	s.errMu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.errMu.Unlock()

	if s.intentionallyClosed.Load() {
		return
	}
	s.disconnectOnce.Do(func() {
		if s.onDisconnect != nil {
			s.onDisconnect(err)
		}
	})
}

// Meta returns the remote host metadata negotiated during session.Hello.
func (s *Session) Meta() app.HostMeta {
	return s.meta
}

// Hello returns the full HelloResponse received from the server.
func (s *Session) Hello() rpc.HelloResponse {
	return s.hello
}

// SetRelayHostsHandler binds a callback for TopicRelayHosts events and atomically returns
// the newest relay host list and its local monotonic sequence number.
func (s *Session) SetRelayHostsHandler(fn func(seq uint64, hosts []rpc.RelayHostInfo)) (uint64, []rpc.RelayHostInfo) {
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	s.onRelayHosts = fn
	if s.hasRelayUpdate {
		return s.relayLocalSeq, slices.Clone(s.latestRelay)
	}
	return 0, slices.Clone(s.hello.RelayHosts)
}

// Bus returns the local eventbus receiving forwarded remote model.Events.
func (s *Session) Bus() *eventbus.Bus {
	return s.bus
}

// Conn returns the underlying multiplexed *rpc.Conn.
func (s *Session) Conn() *rpc.Conn {
	return s.conn
}

// Done is closed when the session's heartbeat/connection monitor exits.
func (s *Session) Done() <-chan struct{} {
	return s.done
}

// Err returns the disconnect error if the session terminated unexpectedly.
func (s *Session) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

// Toolchain queries the remote host's read-only Git/LFS toolchain version and source info.
func (s *Session) Toolchain(ctx context.Context) (gitexec.ToolchainInfo, error) {
	var resp server.WireToolchainInfo
	if err := s.conn.Call(ctx, server.MethodSessionToolchain, nil, &resp); err != nil {
		return gitexec.ToolchainInfo{}, err
	}
	return resp.ToToolchainInfo(), nil
}

// ShutdownDaemon requests graceful shutdown of a remote Unix socket daemon.
func (s *Session) ShutdownDaemon(ctx context.Context, reason string) (bool, error) {
	var resp rpc.DaemonShutdownResponse
	if err := s.conn.Call(ctx, rpc.MethodDaemonShutdown, rpc.DaemonShutdownRequest{Reason: reason}, &resp); err != nil {
		return false, err
	}
	return resp.Accepted, nil
}

// Close intentionally closes the RPC session without triggering OnDisconnect.
func (s *Session) Close() error {
	s.intentionallyClosed.Store(true)
	s.cancel()
	err := s.conn.Close()
	<-s.done
	return err
}
