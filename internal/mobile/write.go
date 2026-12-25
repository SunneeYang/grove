package mobile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"time"

	"grove/internal/app"
	"grove/internal/core/diff"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/worktree"
)

func (c *Controller) Actions() Actions {
	return Actions{
		Preview: c.preview, Pair: c.pair, RemoveHost: c.removeHost, Reconnect: c.reconnect, Refresh: c.refresh, Pin: c.pin, Answer: c.answerPrompt,
		Select: c.choose, RefreshHeadMessage: c.refreshHeadMessage, ShowFile: c.showFile, History: c.history, FilterHistory: c.filterHistory, Detail: c.detail, CheckConflicts: c.checkConflicts,
		Stage:       func(t Target, path string, undo bool) { c.stage(t, path, undo, false) },
		StageAll:    func(t Target, undo bool) { c.stage(t, "", undo, true) },
		Hunk:        c.hunk,
		DiscardHunk: c.discardHunk,
		Discard:     c.discard,
		Commit:      c.commit,
		Fetch: func(t Target) {
			c.writeScoped(t, "Fetch", checkScope{metadataOnly: true}, func(w write) error { return w.svc.Workspace.Fetch(w.ctx, w.path) })
		},
		Push: func(t Target) {
			c.writeScoped(t, "Push", checkScope{metadataOnly: true}, func(w write) error { return w.push() })
		},
		PushWithOptions: c.pushWithOptions,
		PullFF: func(t Target) { c.pull(t, model.PullFFOnly) },
		Pull:   c.pull,
		Continue: func(t Target) {
			c.write(t, "Continue", func(w write) error {
				if !w.Operation.InProgress || w.Operation.HasConflicts {
					return errors.New("No operation to continue, or conflicts remain.")
				}
				_, err := w.svc.Branch.ContinueOperation(w.ctx, w.path)
				return err
			})
		},
		Skip: func(t Target) {
			c.writeScoped(t, "Skip", checkScope{abort: true}, func(w write) error {
				if !w.Operation.InProgress {
					return errStale
				}
				switch w.Operation.Kind {
				case model.OpRebase, model.OpCherryPick, model.OpRevert:
				default:
					return errors.New("Only rebase, cherry-pick, and revert operations can be skipped.")
				}
				_, err := w.svc.Branch.SkipOperation(w.ctx, w.path)
				return err
			})
		},
		Abort: func(t Target) {
			c.writeScoped(t, "Abort", checkScope{abort: true}, func(w write) error {
				if !w.Operation.InProgress {
					return errStale
				}
				return w.svc.Branch.AbortOperation(w.ctx, w.path)
			})
		},
		ResolveConflict: func(t Target, path string, resolution model.ConflictResolution) {
			c.writeScoped(t, "Resolve", checkScope{files: diff.ReviewOptions{Path: path}}, func(w write) error {
				if w.File.Commit != "" || path == "" || path == "." || !fs.ValidPath(path) {
					return errStale
				}
				if !slices.Contains(w.Operation.ConflictFiles, path) {
					return errStale
				}
				return w.svc.Branch.ResolveConflict(w.ctx, w.path, path, resolution)
			})
		},
		LFSPull: c.lfsPull,
		Switch: func(t Target, name string) {
			c.write(t, "Switch", func(w write) error {
				target, err := w.validateSwitchTarget(name)
				if err != nil {
					return err
				}
				if len(w.Changes) > 0 {
					return errors.New("Commit or stash changes before switching branches.")
				}
				_, err = w.svc.Branch.Switch(w.ctx, w.path, target)
				return err
			})
		},
		StashAndSwitch: c.stashAndSwitch,
		SaveStash:      c.saveStash,
		ApplyStash:     c.applyStash,
		PopStash:       c.popStash,
		DropStash:      c.dropStash,
		CreateBranch: func(t Target, name string) {
			c.writeScoped(t, "Create Branch", checkScope{metadataOnly: true}, func(w write) error {
				_, err := w.svc.Branch.CreateBranch(w.ctx, w.path, name, t.Head, false)
				return err
			})
		},
		CreateBranchAt: c.createBranchAt,
		CheckoutCommit: c.checkoutCommit,
		CherryPick:     c.cherryPick,
		Revert:         c.revert,
		DeleteBranch: func(t Target, name string) {
			c.writeScoped(t, "Delete Branch", checkScope{metadataOnly: true}, func(w write) error {
				b, ok := w.findLocalBranch(name)
				local := app.CheckoutLocalName(b)
				if !ok || b.IsCurrent || local == "" || app.FindBranchWorktree(w.Repo.Worktrees, local, w.path) != "" {
					return errStale
				}
				_, err := w.svc.Branch.DeleteBranch(w.ctx, w.path, b.FullRef, false, "")
				return err
			})
		},
		CreateWorktree: c.createWorktree, RemoveWorktree: c.removeWorktree,
	}
}

type write struct {
	State
	svc  *app.Services
	ctx  context.Context
	path string
}

type checkScope struct {
	files        diff.ReviewOptions
	metadataOnly bool
	abort        bool
	headMessage  bool
	removePath   string
	stashRef     string
}

func unverified(f diff.ReviewedFile) error {
	reason := "Could not read the full contents"
	switch f.Problem {
	case "binary":
		reason = "Can't preview the entire binary file"
	case "truncated":
		reason = "File too large or diff truncated"
	case "media":
		reason = "Could not read the image or table"
	}
	return fmt.Errorf("%s. Action canceled for %s", reason, f.Change.Path)
}

func (scope checkScope) verifyFile(r review, f diff.ReviewedFile) error {
	if f.Digest != "" {
		return nil
	}
	if !scope.abort || f.Change.Status != "?" || f.Change.Staged || f.Problem != "binary" {
		return unverified(f)
	}
	// Merge abort restores HEAD. A staged deletion or rename can make a
	// HEAD path appear untracked. Other sequencers may rewind to a different
	// tree, so the current index and HEAD cannot prove the file is unrelated.
	if r.operation.Kind != model.OpMerge || f.UntrackedDigest == "" || r.repo.HeadSHA == "" {
		return fmt.Errorf("Can't verify that aborting will preserve this untracked file. Back it up and move it first: %s", f.Change.Path)
	}
	for _, other := range r.summary.Files {
		if other.Change.Status == "?" {
			continue
		}
		for _, name := range []string{other.Change.Path, other.Change.OldPath} {
			if name == "" {
				continue
			}
			a, b := strings.ToLower(name)+"/", strings.ToLower(f.Change.Path)+"/"
			if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return fmt.Errorf("Abort canceled. An untracked file overlaps a path to restore: %s", f.Change.Path)
			}
		}
	}
	return nil
}

func (scope checkScope) verifyWorktree(seen, fresh model.RepoSummary) error {
	if scope.removePath == "" {
		return nil
	}
	for _, wt := range seen.Worktrees {
		if wt.Path == scope.removePath && slices.Contains(fresh.Worktrees, wt) {
			return nil
		}
	}
	return errStale
}

func (scope checkScope) verifyStashItems(seen, fresh []model.StashItem) error {
	if scope.stashRef == "" {
		return nil
	}
	find := func(items []model.StashItem) (model.StashItem, bool) {
		for _, item := range items {
			if item.Ref == scope.stashRef {
				return item, true
			}
		}
		return model.StashItem{}, false
	}
	a, okA := find(seen)
	b, okB := find(fresh)
	if !okA || !okB || a.Index != b.Index || a.Hash == "" || a.Hash != b.Hash {
		return errStale
	}
	return nil
}

func (scope checkScope) verifyStash(seen, fresh review) error {
	if scope.stashRef == "" {
		return nil
	}
	if fresh.stashErr != "" {
		return errStale
	}
	return scope.verifyStashItems(seen.stashes, fresh.stashes)
}

// shortcut: path/index-based RPCs cannot provide filesystem-level atomicity without a peer-side conditional-write RPC.
func (scope checkScope) verifyFinal(ctx context.Context, svc *app.Services, path string, prior review) error {
	if scope.files != (diff.ReviewOptions{}) {
		reviewer, ok := svc.Diff.(diff.Reviewer)
		if !ok {
			return errStale
		}
		latest, err := reviewer.ReviewChanges(ctx, path, scope.files)
		if err != nil {
			return errStale
		}
		if scope.files.Path == "" && (prior.summary.Index == "" || latest.Index == "" || latest.Index != prior.summary.Index) {
			return errStale
		}
		var expected []diff.ReviewedFile
		for _, f := range prior.summary.Files {
			if scope.files.Includes(f.Change) {
				expected = append(expected, f)
			}
		}
		for _, f := range latest.Files {
			if f.Digest == "" {
				return errStale
			}
		}
		if !slices.Equal(expected, latest.Files) {
			return errStale
		}
	}
	if scope.stashRef != "" {
		if svc.Stash == nil {
			return errStale
		}
		items, err := svc.Stash.List(ctx, path)
		if err != nil {
			return errStale
		}
		if err := scope.verifyStashItems(prior.stashes, items); err != nil {
			return err
		}
	}
	return nil
}

// The controller version identifies the displayed selection. At the Peer,
// independently verify checkout and conflicts, then just the content the
// operation can change. A commit includes the complete index, even for amend.
func (scope checkScope) verify(seen, fresh review) error {
	a, b := seen.repo, fresh.repo
	if a.Path != b.Path || a.Branch != b.Branch || a.Detached != b.Detached || a.HeadSHA != b.HeadSHA || !reflect.DeepEqual(seen.operation, fresh.operation) {
		return errStale
	}
	if scope.files.Path == "" && (a.Ahead != b.Ahead || a.Behind != b.Behind || seen.upstream != fresh.upstream || seen.push != fresh.push || !slices.Equal(seen.branches, fresh.branches)) {
		return errStale
	}
	if err := scope.verifyStash(seen, fresh); err != nil {
		return err
	}
	if scope.metadataOnly {
		// Legacy desktops list worktrees but cannot verify a confirmed
		// branch and HEAD on removal. Never fall back to a path-only RPC.
		if scope.removePath != "" && seen.summary.Index == "" {
			return errors.New("Can't verify the worktree. Update Grove on your computer before removing it.")
		}
		return scope.verifyWorktree(a, b)
	}
	if seen.summary.Index == "" || fresh.summary.Index == "" {
		return errors.New("Can't verify files and the index. Update Grove on your computer.")
	}
	if scope.files.Path == "" && seen.summary.Index != fresh.summary.Index {
		return errStale
	}
	var expected []diff.ReviewedFile
	for _, f := range seen.summary.Files {
		if !scope.files.Includes(f.Change) {
			continue
		}
		if err := scope.verifyFile(seen, f); err != nil {
			return err
		}
		expected = append(expected, f)
	}
	for _, f := range fresh.summary.Files {
		if err := scope.verifyFile(fresh, f); err != nil {
			return err
		}
	}
	if !slices.Equal(expected, fresh.summary.Files) {
		return errStale
	}
	if scope.files == (diff.ReviewOptions{}) && fresh.digest != seen.digest {
		return errStale
	}
	return nil
}

func (c *Controller) write(t Target, name string, fn func(write) error) {
	c.writeScoped(t, name, checkScope{}, fn)
}

func (c *Controller) writeScoped(t Target, name string, scope checkScope, fn func(write) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if s.Busy != "" || c.ctx.Err() != nil {
		return
	}
	if !c.readable(t) || !s.CanWrite {
		s.Error, s.ErrorDiagnosis = errStale.Error(), nil
		c.notify()
		return
	}
	if (s.Operation.InProgress || s.Operation.HasConflicts) && name != "Continue" && name != "Skip" && name != "Abort" && name != "Stage" && name != "Resolve" {
		s.Error, s.ErrorDiagnosis = "Finish the current Git operation first.", nil
		c.notify()
		return
	}
	svc, seen, prior := c.service, *s, c.review
	s.Busy, s.Error, s.ErrorDiagnosis, s.Notice = name, "", nil, ""
	s.CanWrite, s.CanPush, s.CanAmend = false, false, false
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Minute)
	c.stopWrite = cancel
	c.tasks.Go(func() {
		defer cancel()
		fresh, err := inspect(ctx, svc, t.Key.Path, scope)
		if err == nil {
			err = scope.verify(prior, fresh)
		}
		if err == nil {
			// Check the checkout first, then re-verify targeted file digests or stash hashes immediately before mutating.
			var last model.RepoSummary
			last, err = svc.Workspace.RefreshRepo(ctx, t.Key.Path)
			if err == nil && (last.Path != t.Key.Path || last.Branch != t.Branch || last.HeadSHA != t.Head || last.LastError != "") {
				err = errStale
			}
			if err == nil {
				err = scope.verifyWorktree(seen.Repo, last)
			}
		}
		if err == nil {
			err = scope.verifyFinal(ctx, svc, t.Key.Path, prior)
		}
		if err == nil {
			c.mu.Lock()
			valid := ctx.Err() == nil && c.active(t, svc)
			c.mu.Unlock()
			if valid {
				err = fn(write{seen, svc, ctx, t.Key.Path})
			} else {
				err = errStale
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.cancelPrompt()
		c.stopWrite = nil
		s.Busy = ""
		if err != nil {
			setStateError(s, err)
		} else if s.Notice == "" {
			s.Notice = name + " completed"
		}
		c.reload()
	})
}

func setStateError(s *State, err error) {
	if err == nil {
		s.Error, s.ErrorDiagnosis = "", nil
		return
	}
	diag := app.DiagnoseGitError(err).ForBranchContext(s.Repo.Branch, s.Upstream)
	if diag.Kind != "" {
		msg := diag.Summary
		if prefix, _, ok := strings.Cut(err.Error(), ": "); ok &&
			strings.Contains(strings.ToLower(prefix), "succeeded") &&
			!strings.Contains(strings.ToLower(msg), strings.ToLower(prefix)) {
			msg = prefix + ": " + diag.Summary
		}
		s.Error = msg
		s.ErrorDiagnosis = &diag
		return
	}
	s.Error = err.Error()
	s.ErrorDiagnosis = nil
}

func (c *Controller) active(t Target, svc *app.Services) bool {
	return c.ctx.Err() == nil && !c.paused && c.state.Target == t && svc == c.service && svc == c.mgr.ServicesForHost(t.Key.HostID)
}

func stagePaths(changes []Change, path string, undo, all bool) []string {
	var paths []string
	if !all && path == "" {
		return nil
	}
	for _, ch := range changes {
		if !all && path != ch.Path {
			continue
		}
		f := ch.Unstaged
		if undo {
			f = ch.Staged
		}
		if f == nil {
			continue
		}
		if f.Status == "U" {
			if all && !undo {
				continue
			}
			return nil
		}
		if f.Path == "." || !fs.ValidPath(f.Path) || f.Path != ch.Path {
			return nil
		}
		paths = append(paths, f.Path)
		if f.Status == "R" {
			if f.OldPath == "." || !fs.ValidPath(f.OldPath) {
				return nil
			}
			paths = append(paths, f.OldPath)
		}
	}
	return paths
}

func (c *Controller) stage(t Target, path string, undo, all bool) {
	c.writeScoped(t, "Stage", checkScope{files: diff.ReviewOptions{Path: path, StagedOnly: all && undo, UnstagedOnly: all && !undo}}, func(w write) error {
		if w.File.Commit != "" {
			return errStale
		}
		paths := stagePaths(w.Changes, path, undo, all)
		if len(paths) == 0 {
			return errors.New("No eligible files.")
		}
		if undo {
			return w.svc.Diff.UnstageFiles(w.ctx, w.path, paths)
		}
		return w.svc.Diff.StageFiles(w.ctx, w.path, paths)
	})
}

func (c *Controller) hunk(t Target, f File, index int) {
	c.writeScoped(t, "Hunk", checkScope{files: diff.ReviewOptions{Path: f.Path}}, func(w write) error {
		d := w.Diff
		if d == nil || d.Truncated || d.TooLarge || d.IsBinary || f.Commit != "" || w.File != f || d.Path != f.Path || d.OldPath != "" || index < 0 || index >= len(d.Hunks) || !hasFile(w.State, f) {
			return errStale
		}
		return w.svc.Diff.StageHunk(w.ctx, w.path, f.Path, d.Hunks[index], f.Staged)
	})
}

func (c *Controller) discardHunk(t Target, f File, index int) {
	c.writeScoped(t, "Discard Hunk", checkScope{files: diff.ReviewOptions{Path: f.Path}}, func(w write) error {
		d := w.Diff
		if d == nil || f.Staged || f.Commit != "" || d.Truncated || d.TooLarge || d.IsBinary || w.File != f || d.Path != f.Path || d.OldPath != "" || index < 0 || index >= len(d.Hunks) || !hasFile(w.State, f) {
			return errStale
		}
		return w.svc.Diff.DiscardHunk(w.ctx, w.path, f.Path, d.Hunks[index])
	})
}

func (c *Controller) discard(t Target, path string) {
	c.writeScoped(t, "Discard", checkScope{files: diff.ReviewOptions{Path: path}}, func(w write) error {
		if w.File.Commit != "" {
			return errStale
		}
		for _, ch := range w.Changes {
			if ch.Path != path || path == "" || ch.Unstaged == nil {
				continue
			}
			switch ch.Unstaged.Status {
			case "M", "D", "?", "??":
				return w.svc.Diff.DiscardFiles(w.ctx, w.path, []string{path})
			}
		}
		return errors.New("Only unstaged changes and untracked files can be discarded.")
	})
}

func (w write) push() error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if !w.CanPush {
		if w.PushDisabledReason != "" {
			return errors.New(w.PushDisabledReason)
		}
		return errors.New("Track a branch with the same name on origin and pull any updates, or publish to origin.")
	}
	_, err := w.svc.Diff.Push(w.ctx, w.path, diff.PushOptions{Remote: "origin", Branch: w.Target.Branch, SetUpstream: w.Upstream == ""})
	return err
}

func (c *Controller) pushWithOptions(t Target, opts diff.PushOptions) {
	c.writeScoped(t, "Push", checkScope{metadataOnly: true}, func(w write) error {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if w.Operation.InProgress || w.Operation.HasConflicts {
			return errors.New("Finish the Git operation and resolve any conflicts first.")
		}
		branchArg := strings.TrimSpace(opts.Branch)
		if branchArg == "" {
			if w.Repo.Detached || w.Target.Branch == "" {
				return errors.New("Select a local branch to push.")
			}
			branchArg = w.Target.Branch
		}
		b, ok := w.findLocalBranch(branchArg)
		if !ok {
			return errStale
		}
		localName := app.PushLocalBranchName(b)
		remote := strings.TrimSpace(opts.Remote)
		if remote == "" {
			remote = "origin"
		}
		hasRemoteRef := slices.ContainsFunc(w.Branches, func(ref model.BranchInfo) bool {
			return ref.IsRemote && strings.HasPrefix(ref.FullRef, "refs/remotes/"+remote+"/")
		})
		if !hasRemoteRef {
			return fmt.Errorf("No branches found on %s. Push from your computer first.", remote)
		}
		dstBranch := strings.TrimSpace(opts.RemoteBranch)
		if dstBranch == "" {
			dstBranch = localName
		}
		sameUpstream := b.UpstreamRef == "refs/remotes/"+remote+"/"+dstBranch
		if !opts.ForceWithLease && sameUpstream && (b.Behind > 0 || (b.IsCurrent && w.Repo.Behind > 0)) {
			return errors.New("This branch is behind. Pull before pushing, or enable Force push.")
		}
		_, err := w.svc.Diff.Push(w.ctx, w.path, diff.PushOptions{
			Remote:         remote,
			Branch:         localName,
			RemoteBranch:   opts.RemoteBranch,
			SetUpstream:    opts.SetUpstream,
			ForceWithLease: opts.ForceWithLease,
			PushAllTags:    opts.PushAllTags,
		})
		return err
	})
}

func (c *Controller) pull(t Target, strategy model.PullStrategy) {
	c.write(t, "Pull", func(w write) error {
		switch strategy {
		case model.PullFFOnly, model.PullRebase, model.PullMerge:
		default:
			return fmt.Errorf("Unsupported pull strategy: %q", strategy)
		}
		if w.Upstream == "" || len(w.Changes) > 0 {
			if strategy == model.PullFFOnly {
				return errors.New("Fast-forward pulls require a clean worktree and an upstream branch.")
			}
			return errors.New("Pulls require a clean worktree and an upstream branch.")
		}
		_, err := w.svc.Branch.Pull(w.ctx, w.path, strategy)
		return err
	})
}

func (c *Controller) commit(t Target, message string, amend, push bool) {
	c.writeScoped(t, "Commit", checkScope{files: diff.ReviewOptions{StagedOnly: true}}, func(w write) error {
		if w.Repo.Detached || t.Branch == "" || push && !w.CanPush {
			return errors.New("Can't commit or push on this branch.")
		}
		if !amend && (strings.TrimSpace(message) == "" || !slices.ContainsFunc(w.Changes, func(ch Change) bool { return ch.Staged != nil })) {
			return errors.New("Enter a message and stage changes first.")
		}
		if amend && (push || !w.CanAmend) {
			return errors.New("Only unpushed commits can be amended. Push separately.")
		}
		hash, err := w.svc.Diff.Commit(w.ctx, w.path, diff.CommitOptions{Message: message, Amend: amend})
		if err != nil {
			if w.ctx.Err() != nil {
				return errors.New("Commit unconfirmed. Reconnect and check history before trying again.")
			}
			return err
		}
		if hash == "" {
			return errors.New("No commit ID received. Refresh to verify the commit.")
		}
		c.mu.Lock()
		c.state.Committed = &t
		c.state.Notice = "Committed " + hash
		if push {
			c.state.Busy = "Push"
		}
		c.notify()
		c.mu.Unlock()
		if !push {
			return nil
		}
		after, err := inspect(w.ctx, w.svc, w.path, checkScope{metadataOnly: true})
		c.mu.Lock()
		ok := err == nil && w.ctx.Err() == nil && c.active(t, w.svc) && after.repo.Branch == t.Branch && after.repo.HeadSHA == hash && after.push && after.upstream == w.Upstream && !after.operation.InProgress && !after.operation.HasConflicts
		c.mu.Unlock()
		if !ok {
			return errors.New("Commit succeeded. Branch status unknown. Push skipped.")
		}
		if err := w.push(); err != nil {
			if w.ctx.Err() != nil {
				return errors.New("Commit succeeded. Push unconfirmed. Refresh to verify.")
			}
			return fmt.Errorf("Commit succeeded, but push failed: %w", err)
		}
		c.mu.Lock()
		c.state.Notice = "Committed and pushed " + hash
		c.mu.Unlock()
		return nil
	})
}

func (w write) findLocalBranch(name string) (model.BranchInfo, bool) {
	if strings.HasPrefix(name, "refs/remotes/") {
		return model.BranchInfo{}, false
	}
	if strings.HasPrefix(name, "refs/heads/") {
		for _, b := range w.Branches {
			if !b.IsRemote && b.FullRef == name {
				return b, true
			}
		}
		return model.BranchInfo{}, false
	}
	for _, b := range w.Branches {
		if !b.IsRemote && b.FullRef == "refs/heads/"+name {
			return b, true
		}
	}
	for _, b := range w.Branches {
		if !b.IsRemote && b.Name == name {
			return b, true
		}
	}
	if stripped, ok := strings.CutPrefix(name, "heads/"); ok {
		for _, b := range w.Branches {
			if !b.IsRemote && b.FullRef == "refs/heads/"+stripped {
				return b, true
			}
		}
	}
	return model.BranchInfo{}, false
}

func (w write) otherBranch(name string) bool {
	b, ok := w.findLocalBranch(name)
	local := app.CheckoutLocalName(b)
	return ok && !b.IsCurrent && local != "" && app.FindBranchWorktree(w.Repo.Worktrees, local, w.path) == ""
}

func (w write) validateSwitchTarget(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("Invalid target branch.")
	}
	if b, ok := w.findLocalBranch(name); ok {
		local := app.CheckoutLocalName(b)
		if b.IsCurrent {
			return "", errors.New("Already on this branch.")
		}
		if held := app.FindBranchWorktree(w.Repo.Worktrees, local, w.path); held != "" {
			return "", fmt.Errorf("Branch %s is already checked out in worktree %s.", local, held)
		}
		return b.FullRef, nil
	}
	if !strings.HasPrefix(name, "refs/heads/") {
		remoteShort := strings.TrimPrefix(name, "refs/remotes/")
		remoteShort = strings.TrimPrefix(remoteShort, "remotes/")
		remoteRef := "refs/remotes/" + remoteShort
		for _, b := range w.Branches {
			if !b.IsRemote || (b.FullRef != remoteRef && b.Name != name) {
				continue
			}
			local := app.CheckoutLocalName(b)
			if local == "" {
				return "", errors.New("Invalid remote branch name.")
			}
			if held := app.FindBranchWorktree(w.Repo.Worktrees, local, w.path); held != "" {
				return "", fmt.Errorf("Branch %s is already checked out in worktree %s.", local, held)
			}
			for _, lb := range w.Branches {
				if !lb.IsRemote && app.CheckoutLocalName(lb) == local {
					if lb.IsCurrent {
						return "", errors.New("Already on this branch.")
					}
					return "", fmt.Errorf("Local branch %s already exists.", local)
				}
			}
			return b.FullRef, nil
		}
	}
	return "", errors.New("Branch not found.")
}

func (c *Controller) stashAndSwitch(t Target, branch string, reapply bool) {
	op := "Stash & Switch"
	if reapply {
		op = "Stash & Reapply"
	}
	c.write(t, op, func(w write) error {
		target, err := w.validateSwitchTarget(branch)
		if err != nil {
			return err
		}
		var beforeStash app.StashSnapshot
		if reapply {
			beforeStash, err = app.SnapshotTopStash(w.ctx, w.svc.Stash, w.path)
			if err != nil {
				return err
			}
		}
		if _, err = w.svc.Branch.StashAndSwitch(w.ctx, w.path, target, false); err != nil {
			return err
		}
		if reapply {
			label := strings.TrimPrefix(strings.TrimPrefix(target, "refs/heads/"), "refs/remotes/")
			re := app.ReapplyCreatedStash(w.ctx, w.svc.Branch, w.svc.Stash, w.path, label, beforeStash)
			if re.Error != "" {
				return errors.New(re.Error)
			}
		}
		return nil
	})
}

func (c *Controller) saveStash(t Target, message string, includeUntracked bool) {
	c.write(t, "Save Stash", func(w write) error {
		if w.svc.Stash == nil {
			return errors.ErrUnsupported
		}
		if len(w.Changes) == 0 {
			return errors.New("No changes to stash.")
		}
		if !includeUntracked && !slices.ContainsFunc(w.Changes, func(ch Change) bool {
			return ch.Staged != nil || (ch.Unstaged != nil && ch.Unstaged.Status != "?" && ch.Unstaged.Status != "??")
		}) {
			return errors.New("No tracked changes to stash.")
		}
		_, err := w.svc.Stash.Save(w.ctx, w.path, stash.SaveOptions{
			Message:          strings.TrimSpace(message),
			IncludeUntracked: includeUntracked,
		})
		return err
	})
}

func (c *Controller) applyStash(t Target, index int) {
	ref := fmt.Sprintf("stash@{%d}", index)
	c.writeScoped(t, "Apply Stash", checkScope{stashRef: ref}, func(w write) error {
		if w.svc.Stash == nil {
			return errors.ErrUnsupported
		}
		return w.svc.Stash.Apply(w.ctx, w.path, ref)
	})
}

func (c *Controller) popStash(t Target, index int) {
	ref := fmt.Sprintf("stash@{%d}", index)
	c.writeScoped(t, "Apply & Delete Stash", checkScope{stashRef: ref}, func(w write) error {
		if w.svc.Stash == nil {
			return errors.ErrUnsupported
		}
		return w.svc.Stash.Pop(w.ctx, w.path, ref)
	})
}

func (c *Controller) dropStash(t Target, index int) {
	ref := fmt.Sprintf("stash@{%d}", index)
	c.writeScoped(t, "Drop Stash", checkScope{metadataOnly: true, stashRef: ref}, func(w write) error {
		if w.svc.Stash == nil {
			return errors.ErrUnsupported
		}
		return w.svc.Stash.Drop(w.ctx, w.path, ref)
	})
}

func (c *Controller) createBranchAt(t Target, name, startPoint string) {
	c.writeScoped(t, "Create Branch", checkScope{metadataOnly: true}, func(w write) error {
		name, startPoint = strings.TrimSpace(name), strings.TrimSpace(startPoint)
		if name == "" || startPoint == "" {
			return errors.New("A branch name and starting commit are required.")
		}
		_, err := w.svc.Branch.CreateBranch(w.ctx, w.path, name, startPoint, false)
		return err
	})
}

func (c *Controller) checkoutCommit(t Target, hash string) {
	c.write(t, "Checkout Commit", func(w write) error {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			return errStale
		}
		if len(w.Changes) > 0 {
			return errors.New("Commit or stash changes before checking out a commit.")
		}
		_, err := w.svc.Branch.CheckoutCommit(w.ctx, w.path, hash)
		return err
	})
}

func (c *Controller) cherryPick(t Target, hash string) {
	c.write(t, "Cherry-Pick", func(w write) error {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			return errStale
		}
		if len(w.Changes) > 0 {
			return errors.New("Commit or stash changes before cherry-picking.")
		}
		_, err := w.svc.Branch.CherryPick(w.ctx, w.path, hash)
		return err
	})
}

func (c *Controller) revert(t Target, hash string) {
	c.write(t, "Revert", func(w write) error {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			return errStale
		}
		if len(w.Changes) > 0 {
			return errors.New("Commit or stash changes before reverting.")
		}
		_, err := w.svc.Branch.Revert(w.ctx, w.path, hash)
		return err
	})
}

func (c *Controller) createWorktree(t Target, branch, path string, newBranch bool) {
	c.writeScoped(t, "Create Worktree", checkScope{metadataOnly: true}, func(w write) error {
		if !newBranch {
			b, ok := w.findLocalBranch(branch)
			local := app.CheckoutLocalName(b)
			if !ok || b.IsCurrent || local == "" || app.FindBranchWorktree(w.Repo.Worktrees, local, w.path) != "" {
				return errStale
			}
			branch = local
		}
		opts := worktree.CreateOptions{Branch: branch, NewBranch: newBranch, TargetPath: path}
		if newBranch {
			opts.BaseRef = t.Head
		}
		_, err := w.svc.Worktree.Create(w.ctx, w.path, opts)
		return err
	})
}

func (c *Controller) removeWorktree(t Target, path string) {
	c.writeScoped(t, "Remove Worktree", checkScope{metadataOnly: true, removePath: path}, func(w write) error {
		for _, wt := range w.Repo.Worktrees {
			if wt.Path == path && path != w.path && !wt.IsMain && !wt.IsDirty && !wt.Locked && !wt.IsPrunable && !wt.IsDetached && wt.Branch != "" && wt.HeadSHA != "" {
				return w.svc.Worktree.SafeRemove(w.ctx, w.path, path, worktree.RemoveOptions{ExpectedBranch: wt.Branch, ExpectedHead: wt.HeadSHA})
			}
		}
		return errors.New("Only other clean, unlocked worktrees on a branch can be removed.")
	})
}

func (c *Controller) lfsPull(t Target, path string) {
	c.writeScoped(t, "LFS Pull", checkScope{files: diff.ReviewOptions{Path: path}}, func(w write) error {
		if w.Presence != lfs.PresencePointer || w.File.Path != path || path == "" || strings.ContainsAny(path, "*?[],!\\") {
			return errors.New("Select one downloadable LFS pointer.")
		}
		if _, err := w.svc.LFS.Pull(w.ctx, w.path, path); err != nil {
			return err
		}
		if w.Diff == nil || w.svc.LFS.CheckDiffPresence(w.ctx, w.path, *w.Diff) != lfs.PresenceDownloaded {
			return errors.New("LFS download unconfirmed. Refresh to verify.")
		}
		return nil
	})
}
