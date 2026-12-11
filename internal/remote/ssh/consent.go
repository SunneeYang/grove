package ssh

import (
	"context"
	"errors"
)

var (
	ErrConsentRequired = errors.New("explicit user consent is required")
	ErrConsentDeclined = errors.New("user declined remote SSH action")
	ErrSystemdManaged  = errors.New("cannot restart systemd-managed daemon; choose bypass or continue with existing daemon")
)

// UpgradeDecision represents the user's explicit choice when an older remote binary/daemon is detected.
type UpgradeDecision string

const (
	UpgradeDecisionUpgradeRestart UpgradeDecision = "upgrade_restart"
	UpgradeDecisionContinueOld    UpgradeDecision = "continue_old"
	UpgradeDecisionBypassSystemd  UpgradeDecision = "bypass_systemd"
	UpgradeDecisionCancel         UpgradeDecision = "cancel"
)

// UploadConsentRequest carries all details shown before uploading a remote Linux binary.
type UploadConsentRequest struct {
	HostID        string
	HostName      string
	SSHTarget     string
	Arch          string
	OldVersion    string
	NewVersion    string
	Source        string
	Destination   string
	ManualCommand string
}

// StartConsentRequest carries details shown before starting remote-serve --stdio or bridging grove.sock.
type StartConsentRequest struct {
	HostID          string
	HostName        string
	SSHTarget       string
	Version         string
	Command         string
	Lifecycle       string
	UseDaemonBridge bool
	SocketPath      string
}

// StartConsentDecision records whether the user allowed starting the service and whether to remember it.
type StartConsentDecision struct {
	Allowed  bool
	Remember bool
}

// UpgradeConsentRequest carries details shown when an older compatible remote binary or daemon is found.
type UpgradeConsentRequest struct {
	HostID              string
	HostName            string
	SSHTarget           string
	Arch                string
	OldVersion          string
	NewVersion          string
	DaemonRunning       bool
	DaemonManaged       string
	CanRestartDaemon    bool
	BypassSystemdDaemon bool
	Source              string
	Destination         string
}

// ConsentPrompter injects interactive GUI/TUI/CLI confirmation dialogs into the SSH bootstrapper.
// If nil when consent is required, the bootstrapper fails closed with ErrConsentRequired.
type ConsentPrompter interface {
	ConfirmUpload(ctx context.Context, req UploadConsentRequest) (bool, error)
	ConfirmStart(ctx context.Context, req StartConsentRequest) (StartConsentDecision, error)
	ConfirmUpgrade(ctx context.Context, req UpgradeConsentRequest) (UpgradeDecision, error)
}
