package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"grove/internal/core/branch"
	"grove/internal/core/model"
)

type CheckoutPlanKind string

const (
	CheckoutAlreadyCurrent CheckoutPlanKind = "already_current"
	CheckoutHeldByWorktree CheckoutPlanKind = "held_by_worktree"
	CheckoutNeedsStash     CheckoutPlanKind = "needs_stash"
	CheckoutReady          CheckoutPlanKind = "ready"
)

type CheckoutPlan struct {
	Kind         CheckoutPlanKind
	Target       model.BranchInfo
	LocalName    string
	BaseRef      string
	WorktreePath string
}

type CheckoutRequest struct {
	TargetPath   string
	Target       model.BranchInfo
	BaseRef      string
	CommitHash   string
	SaveStash    bool
	ReapplyStash bool
}

type CheckoutOutcomeKind string

const (
	CheckoutSucceeded             CheckoutOutcomeKind = "succeeded"
	CheckoutOutcomeHeldByWorktree CheckoutOutcomeKind = "held_by_worktree"
	CheckoutOutcomeNeedsStash     CheckoutOutcomeKind = "needs_stash"
)

type CheckoutOutcome struct {
	Kind          CheckoutOutcomeKind
	Detached      bool
	Label         string
	WorktreePath  string
	SaveStash     bool
	Reapplied     bool
	HasConflicts  bool
	ConflictFiles []string
	ReapplyError  string
}

type StashSnapshot struct {
	Count   int
	TopHash string
}

type StashReapplyResult struct {
	Created       bool
	Reapplied     bool
	HasConflicts  bool
	ConflictFiles []string
	Error         string
}

func SnapshotTopStash(ctx context.Context, stashSvc StashService, target string) (StashSnapshot, error) {
	if stashSvc == nil {
		return StashSnapshot{}, errors.ErrUnsupported
	}
	items, err := stashSvc.List(ctx, target)
	if err != nil {
		return StashSnapshot{}, err
	}
	snap := StashSnapshot{Count: len(items)}
	if len(items) > 0 {
		snap.TopHash = items[0].Hash
	}
	return snap, nil
}

// ReapplyCreatedStash pops the newest stash only if a new entry was pushed since before.
func ReapplyCreatedStash(ctx context.Context, branchSvc BranchService, stashSvc StashService, target, label string, before StashSnapshot) StashReapplyResult {
	if stashSvc == nil {
		return StashReapplyResult{
			Created: true,
			Error:   fmt.Sprintf("Switched to '%s', but stash service is unavailable to reapply saved changes.", label),
		}
	}
	after, err := stashSvc.List(ctx, target)
	if err != nil {
		return StashReapplyResult{
			Created: true,
			Error:   fmt.Sprintf("Switched to '%s', but could not inspect saved stash to reapply: %v", label, err),
		}
	}
	if len(after) == 0 || (len(after) == before.Count && after[0].Hash == before.TopHash) {
		return StashReapplyResult{}
	}
	ref := after[0].Ref
	popErr := stashSvc.Pop(ctx, target, ref)
	if popErr == nil {
		return StashReapplyResult{Created: true, Reapplied: true}
	}
	if branchSvc != nil {
		if state, stErr := branchSvc.OperationState(ctx, target); stErr == nil && state.HasConflicts {
			return StashReapplyResult{
				Created:       true,
				HasConflicts:  true,
				ConflictFiles: state.ConflictFiles,
				Error: fmt.Sprintf("Switched to '%s', but reapplying stashed changes caused conflicts in %d file(s). Your changes remain saved in %s.",
					label, len(state.ConflictFiles), ref),
			}
		}
	}
	return StashReapplyResult{
		Created: true,
		Error:   fmt.Sprintf("Switched to '%s', but could not reapply stashed changes (%v). Your changes remain saved in %s.", label, popErr, ref),
	}
}

func CheckoutLocalName(b model.BranchInfo) string {
	if b.IsRemote {
		_, local, _ := strings.Cut(strings.TrimPrefix(b.FullRef, "refs/remotes/"), "/")
		return local
	}
	return strings.TrimPrefix(b.FullRef, "refs/heads/")
}

func FindBranchWorktree(worktrees []model.WorktreeInfo, branchName, currentTarget string) string {
	if branchName == "" {
		return ""
	}
	for _, wt := range worktrees {
		if wt.Path != currentTarget && wt.Branch == branchName && !wt.IsPrunable && !wt.IsDetached {
			return wt.Path
		}
	}
	return ""
}

func PlanBranchCheckout(branches []model.BranchInfo, worktrees []model.WorktreeInfo, targetPath, currentBranch string, dirty bool, b model.BranchInfo) CheckoutPlan {
	if b.FullRef != "" {
		if i := slices.IndexFunc(branches, func(x model.BranchInfo) bool { return x.FullRef == b.FullRef }); i >= 0 {
			b = branches[i]
		}
	}
	local := CheckoutLocalName(b)
	plan := CheckoutPlan{Target: b, LocalName: local, BaseRef: b.FullRef}
	if b.IsCurrent || (local != "" && local == currentBranch) {
		plan.Kind = CheckoutAlreadyCurrent
		return plan
	}
	if held := FindBranchWorktree(worktrees, local, targetPath); held != "" {
		plan.Kind = CheckoutHeldByWorktree
		plan.WorktreePath = held
		return plan
	}
	if dirty {
		plan.Kind = CheckoutNeedsStash
		return plan
	}
	plan.Kind = CheckoutReady
	return plan
}

type CommitCheckoutPlan struct {
	CurrentBranch string
	Candidates    []model.BranchInfo
}

func commitBranchLocalName(b model.BranchInfo) string {
	if name := CheckoutLocalName(b); name != "" {
		return name
	}
	if b.IsRemote {
		_, local, _ := strings.Cut(b.Name, "/")
		return local
	}
	return b.Name
}

func commitHashMatches(commitHash, branchHead string) bool {
	if commitHash == "" || branchHead == "" {
		return true
	}
	return strings.HasPrefix(commitHash, branchHead) || strings.HasPrefix(branchHead, commitHash)
}

func isSymbolicRemoteHeadRef(ref string) bool {
	return strings.HasSuffix(ref, "/HEAD") || strings.Contains(ref, "/HEAD -> ")
}

// PlanCommitCheckout resolves branch checkout targets pointing at commit.
// Local branches come first; remotes whose local branch already exists are skipped
// so checking out a commit never lands on a different commit's local branch.
func PlanCommitCheckout(branches []model.BranchInfo, currentBranch string, commit model.CommitItem) CommitCheckoutPlan {
	var plan CommitCheckoutPlan
	localByName := make(map[string]model.BranchInfo, len(branches))
	remoteByName := make(map[string]model.BranchInfo, len(branches))
	localByCheckoutName := make(map[string]struct{}, len(branches))
	for _, b := range branches {
		if b.IsRemote {
			if !isSymbolicRemoteHeadRef(b.FullRef) && !isSymbolicRemoteHeadRef(b.Name) {
				remoteByName[b.Name] = b
			}
			continue
		}
		localByName[b.Name] = b
		if name := commitBranchLocalName(b); name != "" {
			localByCheckoutName[name] = struct{}{}
		}
	}

	var locals, remotes []model.BranchInfo
	seenLocal := make(map[string]struct{})
	seenRemote := make(map[string]struct{})
	for _, raw := range commit.Refs {
		ref := strings.TrimSpace(raw)
		if ref == "" || ref == "HEAD" || strings.HasPrefix(ref, "tag: ") || isSymbolicRemoteHeadRef(ref) {
			continue
		}
		if headName, ok := strings.CutPrefix(ref, "HEAD -> "); ok {
			if b, found := localByName[headName]; found {
				if commitHashMatches(commit.Hash, b.HeadSHA) {
					plan.CurrentBranch = cmp.Or(commitBranchLocalName(b), headName)
				}
			} else if currentBranch == "" || currentBranch == headName {
				plan.CurrentBranch = headName
			}
			continue
		}
		if b, found := localByName[ref]; found {
			if !commitHashMatches(commit.Hash, b.HeadSHA) {
				continue
			}
			localName := cmp.Or(commitBranchLocalName(b), b.Name)
			if b.IsCurrent || (currentBranch != "" && localName == currentBranch) {
				plan.CurrentBranch = localName
				continue
			}
			key := cmp.Or(b.FullRef, b.Name)
			if _, dup := seenLocal[key]; !dup {
				seenLocal[key] = struct{}{}
				locals = append(locals, b)
			}
			continue
		}
		if b, found := remoteByName[ref]; found {
			if !commitHashMatches(commit.Hash, b.HeadSHA) {
				continue
			}
			key := cmp.Or(b.FullRef, b.Name)
			if _, dup := seenRemote[key]; !dup {
				seenRemote[key] = struct{}{}
				remotes = append(remotes, b)
			}
		}
	}

	slices.SortFunc(locals, func(a, b model.BranchInfo) int { return strings.Compare(a.Name, b.Name) })
	var trackable []model.BranchInfo
	for _, b := range remotes {
		localName := commitBranchLocalName(b)
		if localName == "" || localName == plan.CurrentBranch || (currentBranch != "" && localName == currentBranch) {
			continue
		}
		if _, exists := localByCheckoutName[localName]; exists {
			continue
		}
		trackable = append(trackable, b)
	}
	slices.SortFunc(trackable, func(a, b model.BranchInfo) int { return strings.Compare(a.Name, b.Name) })
	plan.Candidates = append(locals, trackable...)
	return plan
}

func ExecuteCheckout(ctx context.Context, branchSvc BranchService, stashSvc StashService, wtSvc WorktreeService, req CheckoutRequest) (CheckoutOutcome, error) {
	target := req.TargetPath
	detach := req.Target.FullRef == ""
	ref := req.BaseRef
	if ref == "" && !detach {
		ref = req.Target.FullRef
	}
	label := cmp.Or(req.Target.Name, strings.TrimPrefix(ref, "refs/tags/"))
	if detach && strings.HasPrefix(ref, "refs/tags/") {
		ref = cmp.Or(req.CommitHash, ref)
	} else if detach {
		label = shortCheckoutCommit(ref)
	}
	outcome := CheckoutOutcome{Detached: detach, Label: label, SaveStash: req.SaveStash}

	state, err := branchSvc.InProgressOperation(ctx, target)
	if err != nil {
		return CheckoutOutcome{}, err
	}
	if state.InProgress {
		return CheckoutOutcome{}, errors.New("Continue or abort the current operation first.")
	}

	local := CheckoutLocalName(req.Target)
	checkWorktrees := func() (string, error) {
		if wtSvc == nil {
			return "", nil
		}
		worktrees, err := wtSvc.List(ctx, target)
		if err != nil {
			return "", err
		}
		return FindBranchWorktree(worktrees, local, target), nil
	}

	needBranches := req.Target.IsRemote
	needWorktrees := req.SaveStash && !detach
	if needBranches && needWorktrees {
		var (
			branches    []model.BranchInfo
			branchErr   error
			held        string
			worktreeErr error
			reads       sync.WaitGroup
		)
		reads.Go(func() { branches, branchErr = branchSvc.ListBranches(ctx, target) })
		reads.Go(func() { held, worktreeErr = checkWorktrees() })
		reads.Wait()
		if branchErr != nil {
			return CheckoutOutcome{}, branchErr
		}
		localRef := "refs/heads/" + local
		if local != "" && slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.FullRef == localRef }) {
			ref = localRef
		}
		if worktreeErr != nil {
			return CheckoutOutcome{}, worktreeErr
		}
		if held != "" {
			outcome.Kind = CheckoutOutcomeHeldByWorktree
			outcome.WorktreePath = held
			return outcome, nil
		}
	} else {
		if needBranches {
			branches, err := branchSvc.ListBranches(ctx, target)
			if err != nil {
				return CheckoutOutcome{}, err
			}
			localRef := "refs/heads/" + local
			if local != "" && slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.FullRef == localRef }) {
				ref = localRef
			}
		}
		if needWorktrees {
			held, err := checkWorktrees()
			if err != nil {
				return CheckoutOutcome{}, err
			}
			if held != "" {
				outcome.Kind = CheckoutOutcomeHeldByWorktree
				outcome.WorktreePath = held
				return outcome, nil
			}
		}
	}

	var beforeStash StashSnapshot
	if req.SaveStash && req.ReapplyStash {
		beforeStash, err = SnapshotTopStash(ctx, stashSvc, target)
		if err != nil {
			return CheckoutOutcome{}, err
		}
	}

	switch {
	case req.SaveStash:
		_, err = branchSvc.StashAndSwitch(ctx, target, ref, detach)
	case detach:
		_, err = branchSvc.CheckoutCommit(ctx, target, ref)
	default:
		_, err = branchSvc.Switch(ctx, target, ref)
	}
	if err == nil {
		outcome.Kind = CheckoutSucceeded
		if req.SaveStash && req.ReapplyStash {
			reapply := ReapplyCreatedStash(ctx, branchSvc, stashSvc, target, outcome.Label, beforeStash)
			outcome.SaveStash = reapply.Created
			outcome.Reapplied = reapply.Reapplied
			outcome.HasConflicts = reapply.HasConflicts
			outcome.ConflictFiles = reapply.ConflictFiles
			outcome.ReapplyError = reapply.Error
		}
		return outcome, nil
	}
	if req.SaveStash {
		return CheckoutOutcome{}, err
	}

	message := strings.ToLower(err.Error())
	if !detach && (strings.Contains(message, "already checked out") || strings.Contains(message, "already used by worktree")) {
		if held, _ := checkWorktrees(); held != "" {
			outcome.Kind = CheckoutOutcomeHeldByWorktree
			outcome.WorktreePath = held
			return outcome, nil
		}
	}
	if errors.Is(err, branch.ErrDirtyWorkingTree) || strings.Contains(message, "would be overwritten by checkout") ||
		strings.Contains(message, "would be removed by checkout") {
		outcome.Kind = CheckoutOutcomeNeedsStash
		return outcome, nil
	}
	return CheckoutOutcome{}, err
}

func shortCheckoutCommit(hash string) string { return hash[:min(7, len(hash))] }
