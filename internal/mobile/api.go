// Package mobile exposes a remote-only Grove workspace. Published snapshots,
// including their slices, maps and pointers, are read-only.
package mobile

import (
	"time"

	"grove/internal/app"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/remote/runtime"
)

// Capture Target when presenting a confirmation. Never substitute a newer one.
type Target struct {
	Key          app.RepoKey
	Branch, Head string
	Version      uint64
}

type Change struct {
	Path                       string
	Staged, Unstaged           *model.FileChange // nil when absent
	StagedHunks, UnstagedHunks int               // -1 when unavailable
}

type File struct {
	Path   string
	Staged bool
	Commit string // full hash for read-only history, empty for working copy
}

type Options struct {
	ContextLines                       int
	IgnoreWhitespace, PixelDiff, Force bool
	Format                             string // table format
	Keys                               []string
	AlignByRow                         bool
	AllTableRows                       bool
}

type Invitation struct {
	ID                   uint64
	Address, Fingerprint string
}

type Prompt struct {
	ID                             uint64
	HostID, HostName, Action, Text string
	Secret                         bool
}

type State struct {
	Hosts                                []runtime.HostSnapshot
	Pinned                               map[app.RepoKey]bool
	Invitation                           *Invitation
	Prompt                               *Prompt
	Target                               Target
	Repo                                 model.RepoSummary
	Changes                              []Change
	Branches                             []model.BranchInfo
	Operation                            model.RepoOperationState
	Upstream                             string
	CanWrite, CanPush                    bool // CanPush also governs commit + push
	Updated                              time.Time
	Loading, LoadingDiff, LoadingHistory bool
	Busy                                 string // active operation, empty when idle
	Error, Notice                        string
	Committed                            *Target // last successful commit's INPUT target, even if push failed
	File                                 File
	Options                              Options
	Diff                                 *model.FileDiff
	Presence                             lfs.Presence
	Graph                                []model.CommitItem
	More                                 bool
	Commit                               *model.CommitItem
	CommitFiles                          []model.FileChange
}

// All actions return immediately. Call with the target from the displayed
// snapshot. Read Error and Notice after completion. Select clears file/history.
type Actions struct {
	Preview                              func(uri string) // empty clears
	Pair                                 func(invitationID uint64, name string, roots []string)
	RemoveHost, Reconnect, Refresh       func(hostID string) // Refresh("") scans all
	Pin                                  func(app.RepoKey)
	Answer                               func(promptID uint64, value string, cancel bool)
	Select                               func(app.RepoKey)
	ShowFile                             func(Target, File, Options) // File{} closes
	History                              func(Target, bool)          // true appends next 200
	Detail                               func(Target, string)        // empty clears commit and its diff
	Stage                                func(target Target, path string, unstage bool)
	StageAll                             func(target Target, unstage bool)
	Hunk                                 func(target Target, file File, index int) // zero based in Diff.Hunks, File.Staged = unstage
	Discard                              func(Target, string)                      // unstaged only, tracked regular files
	Commit                               func(target Target, message string, amend, push bool)
	Fetch, PullFF, Push, Continue, Abort func(Target)
	LFSPull                              func(Target, string)
	Switch, CreateBranch, DeleteBranch   func(Target, string) // create at HEAD, switch separately
	CreateWorktree                       func(target Target, branch, path string, newBranch bool)
	RemoveWorktree                       func(Target, string) // clean, non-current, no branch deletion
}

// Set Secrets = mygo.Secrets and SecretNotFound = mygo.ErrSecretNotFound
// once before Open on Android and iOS. Both are mandatory there.
var Secrets interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
}
var SecretNotFound error
