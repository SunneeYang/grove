package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"grove/internal/core/diff"
	"grove/internal/core/model"
)

// PushTarget describes one destination choice in the Push confirmation dialog.
type PushTarget struct {
	Remote       string
	RemoteBranch string
	Label        string
	IsDefault    bool
	SetUpstream  bool
	CreatesNew   bool
}

// Key uniquely identifies a remote/branch destination pair.
func (t PushTarget) Key() string {
	return t.Remote + "\x00" + t.RemoteBranch
}

// DisplayRef returns "<remote>/<remoteBranch>".
func (t PushTarget) DisplayRef() string {
	if t.Remote == "" {
		return t.RemoteBranch
	}
	if t.RemoteBranch == "" {
		return t.Remote
	}
	return t.Remote + "/" + t.RemoteBranch
}

// PushLocalBranchName returns the local branch name without the refs/heads/ prefix.
func PushLocalBranchName(b model.BranchInfo) string {
	if strings.HasPrefix(b.FullRef, "refs/heads/") {
		return strings.TrimPrefix(b.FullRef, "refs/heads/")
	}
	return b.Name
}

// LocalPushBranches returns all local branches in display order (current worktree branch first).
func LocalPushBranches(branches []model.BranchInfo) []model.BranchInfo {
	out := make([]model.BranchInfo, 0, len(branches))
	for _, b := range branches {
		if !b.IsRemote && PushLocalBranchName(b) != "" {
			out = append(out, b)
		}
	}
	return out
}

// DefaultPushBranch resolves the initially selected local branch for the Push dialog.
// When preferred is set (e.g. from a branch context menu), it selects that local branch.
// Otherwise it selects the checked-out branch of the active worktree (IsCurrent).
// On a detached HEAD without preferred, ok is false so callers require explicit selection.
func DefaultPushBranch(branches []model.BranchInfo, preferred string) (model.BranchInfo, bool) {
	locals := LocalPushBranches(branches)
	if preferred != "" {
		trimmed := strings.TrimPrefix(preferred, "refs/heads/")
		for _, b := range locals {
			if b.FullRef == preferred || PushLocalBranchName(b) == trimmed || b.Name == preferred {
				return b, true
			}
		}
	}
	for _, b := range locals {
		if b.IsCurrent {
			return b, true
		}
	}
	return model.BranchInfo{}, false
}

func splitRemoteBranchRef(fullRef, shortName string) (remote, branch string, ok bool) {
	raw := strings.TrimPrefix(fullRef, "refs/remotes/")
	if raw == fullRef {
		raw = shortName
	}
	remote, branch, ok = strings.Cut(raw, "/")
	if !ok || remote == "" || branch == "" || branch == "HEAD" {
		return "", "", false
	}
	return remote, branch, true
}

// PushTargetsForBranch builds Fork-style destination choices for pushing branch.
// Item 0 is always the default target ("default (<remote>/<branch>)"), followed by
// matching branch names on other known remotes and other existing remote branches.
func PushTargetsForBranch(branch model.BranchInfo, branches []model.BranchInfo, defaultRemote string) []PushTarget {
	localName := PushLocalBranchName(branch)
	if localName == "" {
		return nil
	}
	defRemote := cmp.Or(strings.TrimSpace(defaultRemote), "origin")

	remoteSet := map[string]struct{}{defRemote: {}}
	type remotePair struct {
		remote, branch string
	}
	existingSet := map[string]struct{}{}
	var remoteRefs []remotePair
	for _, rb := range branches {
		if !rb.IsRemote {
			continue
		}
		r, name, ok := splitRemoteBranchRef(rb.FullRef, rb.Name)
		if !ok {
			continue
		}
		remoteSet[r] = struct{}{}
		key := r + "\x00" + name
		if _, dup := existingSet[key]; !dup {
			existingSet[key] = struct{}{}
			remoteRefs = append(remoteRefs, remotePair{remote: r, branch: name})
		}
	}

	upRemote, upBranch, hasUpstream := splitRemoteBranchRef(branch.UpstreamRef, branch.Upstream)
	if hasUpstream {
		remoteSet[upRemote] = struct{}{}
	}

	remotes := make([]string, 0, len(remoteSet))
	for r := range remoteSet {
		remotes = append(remotes, r)
	}
	slices.SortFunc(remotes, func(a, b string) int {
		if a == defRemote && b != defRemote {
			return -1
		}
		if b == defRemote && a != defRemote {
			return 1
		}
		return strings.Compare(a, b)
	})
	slices.SortFunc(remoteRefs, func(a, b remotePair) int {
		if a.remote != b.remote {
			if a.remote == defRemote {
				return -1
			}
			if b.remote == defRemote {
				return 1
			}
			return strings.Compare(a.remote, b.remote)
		}
		return strings.Compare(a.branch, b.branch)
	})

	var targets []PushTarget
	seen := map[string]struct{}{}
	add := func(t PushTarget) {
		k := t.Key()
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		targets = append(targets, t)
	}

	// 1. Default target: configured upstream, or <defaultRemote>/<localName> (auto -u).
	if hasUpstream {
		_, exists := existingSet[upRemote+"\x00"+upBranch]
		add(PushTarget{
			Remote:       upRemote,
			RemoteBranch: upBranch,
			Label:        fmt.Sprintf("default (%s/%s)", upRemote, upBranch),
			IsDefault:    true,
			SetUpstream:  false,
			CreatesNew:   !exists,
		})
	} else {
		_, exists := existingSet[defRemote+"\x00"+localName]
		add(PushTarget{
			Remote:       defRemote,
			RemoteBranch: localName,
			Label:        fmt.Sprintf("default (%s/%s)", defRemote, localName),
			IsDefault:    true,
			SetUpstream:  true,
			CreatesNew:   !exists,
		})
	}

	// 2. Same branch name on other remotes.
	for _, r := range remotes {
		_, exists := existingSet[r+"\x00"+localName]
		add(PushTarget{
			Remote:       r,
			RemoteBranch: localName,
			Label:        r + "/" + localName,
			SetUpstream:  !hasUpstream,
			CreatesNew:   !exists,
		})
	}

	// 3. Other existing remote-tracking branches.
	for _, rp := range remoteRefs {
		add(PushTarget{
			Remote:       rp.remote,
			RemoteBranch: rp.branch,
			Label:        rp.remote + "/" + rp.branch,
			SetUpstream:  false,
			CreatesNew:   false,
		})
	}

	return targets
}

// BuildPushOptions converts a confirmed Push dialog choice into diff.PushOptions.
func BuildPushOptions(branch model.BranchInfo, target PushTarget, pushAllTags, forceWithLease bool) diff.PushOptions {
	localName := PushLocalBranchName(branch)
	opts := diff.PushOptions{
		Remote:         target.Remote,
		Branch:         localName,
		SetUpstream:    target.SetUpstream,
		ForceWithLease: forceWithLease,
		PushAllTags:    pushAllTags,
	}
	if target.RemoteBranch != "" && target.RemoteBranch != localName {
		opts.RemoteBranch = target.RemoteBranch
	}
	return opts
}
