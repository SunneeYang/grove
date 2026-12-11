package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"grove/internal/core/branch"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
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
	TargetPath string
	Target     model.BranchInfo
	BaseRef    string
	CommitHash string
	SaveStash  bool
}

type CheckoutOutcomeKind string

const (
	CheckoutSucceeded             CheckoutOutcomeKind = "succeeded"
	CheckoutOutcomeHeldByWorktree CheckoutOutcomeKind = "held_by_worktree"
	CheckoutOutcomeNeedsStash     CheckoutOutcomeKind = "needs_stash"
)

type CheckoutOutcome struct {
	Kind         CheckoutOutcomeKind
	Detached     bool
	Label        string
	WorktreePath string
	SaveStash    bool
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

func ExecuteCheckout(ctx context.Context, branchSvc *branch.Service, wtSvc *worktree.Service, req CheckoutRequest) (CheckoutOutcome, error) {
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
