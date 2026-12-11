package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"grove/internal/core/branch"
	"grove/internal/core/model"
)

type DeleteBranchOptions struct {
	TargetPath    string
	Branch        model.BranchInfo
	Branches      []model.BranchInfo
	DefaultRemote string
	Force         bool
	DeleteRemote  bool
}

type DeleteBranchResult struct {
	DeletedLocal bool
	RemoteRef    string
	RemoteErr    error
}

func DeleteBranchWithRemote(ctx context.Context, branchSvc *branch.Service, opts DeleteBranchOptions) (DeleteBranchResult, error) {
	if opts.Branch.IsRemote {
		return DeleteBranchResult{}, errors.New("cannot delete a remote branch directly")
	}
	name := cmp.Or(opts.Branch.Name, strings.TrimPrefix(opts.Branch.FullRef, "refs/heads/"))
	if name == "" {
		return DeleteBranchResult{}, errors.New("branch name is required")
	}
	if opts.Branch.IsCurrent {
		return DeleteBranchResult{}, fmt.Errorf("cannot delete the currently checked-out branch %q", name)
	}

	var remoteRef string
	if opts.DeleteRemote {
		target := opts.Branch
		target.Name = name
		remoteRef = branch.MatchingRemoteBranch(target, opts.Branches, cmp.Or(opts.DefaultRemote, "origin"))
	}

	_, err := branchSvc.DeleteBranch(ctx, opts.TargetPath, name, opts.Force, remoteRef)
	if err != nil {
		if remoteRef != "" && strings.Contains(err.Error(), "deleted locally, remote deletion failed:") {
			return DeleteBranchResult{DeletedLocal: true, RemoteRef: remoteRef, RemoteErr: err}, nil
		}
		return DeleteBranchResult{}, err
	}
	return DeleteBranchResult{DeletedLocal: true, RemoteRef: remoteRef}, nil
}

func ValidateGitFlowInit(prod, dev string) error {
	prod = strings.TrimSpace(prod)
	dev = strings.TrimSpace(dev)
	if prod == "" {
		return errors.New("production branch name is required")
	}
	if dev == "" {
		return errors.New("develop branch name is required")
	}
	if prod == dev {
		return errors.New("production and develop branches must be different")
	}
	return nil
}

func FormatCommitMessage(subject, body string) string {
	if body == "" {
		return subject
	}
	return subject + "\n\n" + body
}
