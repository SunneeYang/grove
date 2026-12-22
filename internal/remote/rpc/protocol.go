// Package rpc implements Grove's bidirectional multiplexed JSON frame RPC protocol.
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

const (
	ProtocolVersion = 1

	CapabilityBatchOps = "batch_ops"
	CapabilityDeflate  = "deflate"
	// Only v2 unambiguously identifies the SlimFileDiff envelope.
	CapabilitySlimWire = "slim_wire_v2"
	CapabilityRelay    = "relay"

	// MaxControlFrameBytes caps requests, cancellations, and events at 1 MiB.
	MaxControlFrameBytes = 1 << 20
	// MaxPayloadFrameBytes caps large responses and streams (diffs, images) at 32 MiB.
	MaxPayloadFrameBytes = 32 << 20
)

type FrameKind string

const (
	FrameRequest  FrameKind = "req"
	FrameResponse FrameKind = "res"
	FrameStream   FrameKind = "stream"
	FrameCancel   FrameKind = "cancel"
	FrameEvent    FrameKind = "event"
)

// Standard RPC methods and event topics shared between remote clients and servers.
const (
	MethodBranchInProgressOperations = "branch.InProgressOperations"

	MethodSessionHello   = "session.Hello"
	MethodSessionPing    = "session.Ping"
	MethodAskPassPrompt  = "askpass.Prompt"
	MethodDaemonShutdown = "daemon.Shutdown"

	TopicEvent      = "event"
	TopicWatcher    = "watcher"
	TopicRelayHosts = "relay_hosts"
)

// Wire error codes matching UI-checked sentinel and structured Git errors.
const (
	ErrCodeBranchNotMerged  = "BRANCH_NOT_MERGED"
	ErrCodeDirtyWorkingTree = "DIRTY_WORKING_TREE"
	ErrCodeWorktreeDirty    = "WORKTREE_DIRTY"
	ErrCodeCanceled         = "CANCELED"
	ErrCodeDeadlineExceeded = "DEADLINE_EXCEEDED"
	ErrCodeGitError         = "GIT_ERROR"
	ErrCodePermissionDenied = "PERMISSION_DENIED"
	ErrCodeProtocolMismatch = "PROTOCOL_MISMATCH"
	ErrCodeMethodNotFound   = "METHOD_NOT_FOUND"
	ErrCodeInternal         = "INTERNAL"
)

var (
	ErrPermissionDenied = errors.New("permission denied")
	ErrProtocolMismatch = errors.New("protocol version mismatch")
	ErrMethodNotFound   = errors.New("rpc method not found")
	ErrConnClosed       = errors.New("rpc connection closed")
	ErrFrameTooLarge    = errors.New("rpc frame exceeds maximum size")
	ErrInvalidFrame     = errors.New("invalid rpc frame")
)

type Frame struct {
	Type    FrameKind       `json:"type"`
	ID      uint64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *WireError      `json:"error,omitempty"`
	Kind    string          `json:"kind,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Topic   string          `json:"topic,omitempty"`
}

type WireGitError struct {
	Cmd      []string `json:"cmd,omitempty"`
	Dir      string   `json:"dir,omitempty"`
	ExitCode int      `json:"exit_code"`
	Stdout   string   `json:"stdout,omitempty"`
	Stderr   string   `json:"stderr,omitempty"`
}

type WireError struct {
	Code     string        `json:"code"`
	Message  string        `json:"message"`
	GitError *WireGitError `json:"git_error,omitempty"`
}

func (e *WireError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return "rpc error"
}

type wireSentinelError struct {
	msg    string
	target error
}

func (e *wireSentinelError) Error() string { return e.msg }
func (e *wireSentinelError) Unwrap() error { return e.target }

func restoreSentinel(msg string, target error) error {
	if msg == "" || msg == target.Error() {
		return target
	}
	return &wireSentinelError{msg: msg, target: target}
}

// EncodeError maps a Go error into a structured WireError that preserves UI-checked errors.
func EncodeError(err error) *WireError {
	if err == nil {
		return nil
	}
	var wireErr *WireError
	if errors.As(err, &wireErr) && wireErr != nil {
		cp := *wireErr
		if wireErr.GitError != nil {
			g := *wireErr.GitError
			g.Cmd = slices.Clone(g.Cmd)
			cp.GitError = &g
		}
		return &cp
	}
	switch {
	case errors.Is(err, branch.ErrBranchNotMerged):
		return &WireError{Code: ErrCodeBranchNotMerged, Message: err.Error()}
	case errors.Is(err, branch.ErrDirtyWorkingTree):
		return &WireError{Code: ErrCodeDirtyWorkingTree, Message: err.Error()}
	case errors.Is(err, worktree.ErrWorktreeDirty):
		return &WireError{Code: ErrCodeWorktreeDirty, Message: err.Error()}
	case errors.Is(err, context.Canceled):
		return &WireError{Code: ErrCodeCanceled, Message: err.Error()}
	case errors.Is(err, context.DeadlineExceeded):
		return &WireError{Code: ErrCodeDeadlineExceeded, Message: err.Error()}
	case errors.Is(err, ErrPermissionDenied):
		return &WireError{Code: ErrCodePermissionDenied, Message: err.Error()}
	case errors.Is(err, ErrProtocolMismatch):
		return &WireError{Code: ErrCodeProtocolMismatch, Message: err.Error()}
	case errors.Is(err, ErrMethodNotFound):
		return &WireError{Code: ErrCodeMethodNotFound, Message: err.Error()}
	}
	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) && gitErr != nil {
		return &WireError{
			Code:    ErrCodeGitError,
			Message: err.Error(),
			GitError: &WireGitError{
				Cmd:      slices.Clone(gitErr.Cmd),
				Dir:      gitErr.Dir,
				ExitCode: gitErr.ExitCode,
				Stdout:   gitErr.Stdout,
				Stderr:   gitErr.Stderr,
			},
		}
	}
	return &WireError{Code: ErrCodeInternal, Message: err.Error()}
}

// DecodeError restores a WireError into the original sentinel or *gitexec.GitError.
func DecodeError(w *WireError) error {
	if w == nil {
		return nil
	}
	switch w.Code {
	case ErrCodeBranchNotMerged:
		return restoreSentinel(w.Message, branch.ErrBranchNotMerged)
	case ErrCodeDirtyWorkingTree:
		return restoreSentinel(w.Message, branch.ErrDirtyWorkingTree)
	case ErrCodeWorktreeDirty:
		return restoreSentinel(w.Message, worktree.ErrWorktreeDirty)
	case ErrCodeCanceled:
		return restoreSentinel(w.Message, context.Canceled)
	case ErrCodeDeadlineExceeded:
		return restoreSentinel(w.Message, context.DeadlineExceeded)
	case ErrCodePermissionDenied:
		return restoreSentinel(w.Message, ErrPermissionDenied)
	case ErrCodeProtocolMismatch:
		return restoreSentinel(w.Message, ErrProtocolMismatch)
	case ErrCodeMethodNotFound:
		return restoreSentinel(w.Message, ErrMethodNotFound)
	case ErrCodeGitError:
		if w.GitError != nil {
			return &gitexec.GitError{
				Cmd:      slices.Clone(w.GitError.Cmd),
				Dir:      w.GitError.Dir,
				ExitCode: w.GitError.ExitCode,
				Stdout:   w.GitError.Stdout,
				Stderr:   w.GitError.Stderr,
			}
		}
		return w
	default:
		return w
	}
}

type RelayHostInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OS      string `json:"os,omitempty"`
	Arch    string `json:"arch,omitempty"`
	PathSep string `json:"path_sep,omitempty"`
	Version string `json:"version,omitempty"`
	Status  string `json:"status,omitempty"`
	Online  bool   `json:"online"`
}

type RelayHostsEvent struct {
	Seq   uint64          `json:"seq,omitempty"`
	Hosts []RelayHostInfo `json:"hosts"`
}

type HelloRequest struct {
	ProtocolVersion int      `json:"protocol_version"`
	ClientVersion   string   `json:"client_version"`
	ClientName      string   `json:"client_name,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	Roots           []string `json:"roots,omitempty"`
	TargetHostID    string   `json:"target_host_id,omitempty"`
}

type HelloResponse struct {
	ProtocolVersion int             `json:"protocol_version"`
	ServerVersion   string          `json:"server_version"`
	HostOS          string          `json:"host_os"`
	HostArch        string          `json:"host_arch"`
	PathSep         string          `json:"path_sep"`
	Hostname        string          `json:"hostname"`
	DaemonManaged   string          `json:"daemon_managed,omitempty"`
	TargetHostID    string          `json:"target_host_id,omitempty"`
	Capabilities    []string        `json:"capabilities,omitempty"`
	Roots           []string        `json:"roots,omitempty"`
	RelayHosts      []RelayHostInfo `json:"relay_hosts,omitempty"`
	RelayHostsSeq   uint64          `json:"relay_hosts_seq,omitempty"`
}

type ProtocolInfo struct {
	Version         string   `json:"version"`
	ProtocolVersion int      `json:"protocol_version"`
	DaemonManaged   string   `json:"daemon_managed,omitempty"`
	SocketPath      string   `json:"socket_path,omitempty"`
	Roots           []string `json:"roots,omitempty"`
}

type AskPassPromptRequest struct {
	ParentRequestID uint64              `json:"parent_request_id"`
	HostAction      string              `json:"host_action,omitempty"`
	Prompt          string              `json:"prompt"`
	Kind            gitexec.AskPassKind `json:"kind"`
	IsSecret        bool                `json:"is_secret"`
}

type AskPassPromptResponse struct {
	Value     string `json:"value,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

// AskPassFunc handles a causally bound AskPass prompt for a specific outbound RPC call.
type AskPassFunc func(ctx context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error)

type askPassFuncKey struct{}

// WithAskPassFunc attaches a per-call AskPass handler to ctx so relayed RPCs route prompts back to the caller.
func WithAskPassFunc(ctx context.Context, fn AskPassFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, askPassFuncKey{}, fn)
}

// AskPassFuncFromContext extracts any per-call AskPass override attached by WithAskPassFunc.
func AskPassFuncFromContext(ctx context.Context) AskPassFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(askPassFuncKey{}).(AskPassFunc)
	return fn
}

type DaemonShutdownRequest struct {
	Reason string `json:"reason,omitempty"`
}

type DaemonShutdownResponse struct {
	Accepted bool `json:"accepted"`
}

// WireEvent is the JSON-serializable wire representation of model.Event.
type WireEvent struct {
	Type        model.EventType          `json:"type"`
	At          time.Time                `json:"at"`
	RepoPath    string                   `json:"repo_path,omitempty"`
	Repo        *model.RepoSummary       `json:"repo,omitempty"`
	Batch       *model.BatchProgress     `json:"batch,omitempty"`
	Maintenance *model.MaintenanceResult `json:"maintenance,omitempty"`
	Error       *WireError               `json:"error,omitempty"`
}

func EncodeEvent(e model.Event) WireEvent {
	return WireEvent{
		Type:        e.Type,
		At:          e.At,
		RepoPath:    e.RepoPath,
		Repo:        e.Repo,
		Batch:       e.Batch,
		Maintenance: e.Maintenance,
		Error:       EncodeError(e.Err),
	}
}

func (e WireEvent) Decode() model.Event {
	return model.Event{
		Type:        e.Type,
		At:          e.At,
		RepoPath:    e.RepoPath,
		Repo:        e.Repo,
		Batch:       e.Batch,
		Maintenance: e.Maintenance,
		Err:         DecodeError(e.Error),
	}
}

func frameLimit(kind FrameKind) (int, error) {
	switch kind {
	case FrameRequest, FrameCancel, FrameEvent:
		return MaxControlFrameBytes, nil
	case FrameResponse, FrameStream:
		return MaxPayloadFrameBytes, nil
	default:
		return 0, fmt.Errorf("%w: unknown frame type %q", ErrInvalidFrame, kind)
	}
}
