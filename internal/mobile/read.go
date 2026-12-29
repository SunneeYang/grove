package mobile

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"grove/internal/app"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	remote "grove/internal/remote/runtime"
)

var errStale = errors.New("The selection is out of date. Review the changes again.")

const mobilePreviewMaxImageDim = 1280

type review struct {
	repo               model.RepoSummary
	changes            []Change
	branches           []model.BranchInfo
	stashes            []model.StashItem
	stashErr           string
	operation          model.RepoOperationState
	upstream           string
	headMessage        string
	headMessageErr     string
	push               bool
	pushDisabledReason string
	digest             [32]byte
	summary            diff.Review
}

func canAmendState(s State) bool {
	return s.CanWrite && s.CanPush && !s.Repo.Detached && s.Target.Branch != "" &&
		s.Repo.Ahead >= 1 && s.Repo.Behind == 0 && !s.Operation.InProgress && !s.Operation.HasConflicts
}

func formatCommitMessage(item model.CommitItem) string {
	body := strings.TrimRight(item.Body, "\r\n")
	if strings.TrimSpace(body) == "" {
		return item.Subject
	}
	return item.Subject + "\n\n" + body
}

func inspect(ctx context.Context, svc *app.Services, path string, scope checkScope) (review, error) {
	var r review

	g, child := errgroup.WithContext(ctx)
	g.Go(func() error { var err error; r.repo, err = svc.Workspace.RefreshRepo(child, path); return err })
	g.Go(func() error { var err error; r.operation, err = svc.Branch.OperationState(child, path); return err })
	g.Go(func() error { var err error; r.branches, err = svc.Branch.ListBranches(child, path); return err })
	if svc.Stash != nil {
		g.Go(func() error {
			items, err := svc.Stash.List(child, path)
			if err != nil {
				r.stashErr = err.Error()
			} else {
				r.stashes = items
			}
			return nil
		})
	}
	if !scope.metadataOnly {
		g.Go(func() error {
			if v, ok := svc.Diff.(diff.Reviewer); ok {
				out, err := v.ReviewChanges(child, path, scope.files)
				if !errors.Is(err, errors.ErrUnsupported) {
					r.summary = out
					return err
				}
			}
			// Older desktops can still display changes. Do not infer content
			// equality from the status and numstat fields on that protocol.
			files, err := svc.Diff.ListChanges(child, path)
			for _, f := range files {
				r.summary.Files = append(r.summary.Files, diff.ReviewedFile{Change: f, Hunks: -1})
			}
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return r, err
	}
	if r.repo.Path != path || r.repo.LastError != "" {
		return r, errStale
	}
	if scope.headMessage && r.repo.HeadSHA != "" {
		if svc.History == nil {
			r.headMessageErr = "History unavailable. Could not load the HEAD commit message."
		} else if item, err := svc.History.GetCommitDetail(ctx, path, r.repo.HeadSHA); err != nil {
			r.headMessageErr = err.Error()
		} else if item.Hash != r.repo.HeadSHA {
			r.headMessageErr = errStale.Error()
		} else {
			r.headMessage = formatCommitMessage(item)
		}
	}
	hasOrigin := slices.ContainsFunc(r.branches, func(ref model.BranchInfo) bool {
		return ref.IsRemote && strings.HasPrefix(ref.FullRef, "refs/remotes/origin/")
	})
	var current *model.BranchInfo
	for i := range r.branches {
		b := &r.branches[i]
		if b.IsCurrent {
			if b.FullRef != "refs/heads/"+r.repo.Branch || !strings.HasPrefix(r.repo.HeadSHA, b.HeadSHA) {
				return r, errStale
			}
			current = b
			r.upstream = b.Upstream
		}
	}
	switch {
	case r.operation.InProgress || r.operation.HasConflicts:
		r.pushDisabledReason = "Finish the Git operation and resolve any conflicts first."
	case r.repo.Detached || r.repo.Branch == "" || current == nil:
		r.pushDisabledReason = "Can't push with a detached HEAD."
	case current.UpstreamRef != "":
		hasUpstream := current.UpstreamRef == "refs/remotes/origin/"+r.repo.Branch &&
			slices.ContainsFunc(r.branches, func(ref model.BranchInfo) bool { return ref.FullRef == current.UpstreamRef })
		switch {
		case !hasUpstream:
			r.pushDisabledReason = "This branch must track a branch with the same name on origin."
		case r.repo.Behind > 0 || current.Behind > 0:
			r.pushDisabledReason = "This branch is behind. Pull before pushing."
		default:
			r.push = true
		}
	case !hasOrigin:
		r.pushDisabledReason = "No branches found on origin. Push from your computer first."
	case r.repo.Behind > 0 || current.Behind > 0:
		r.pushDisabledReason = "This branch is behind. Pull before pushing."
	default:
		r.push = true
	}

	byPath := map[string]int{}
	for i, file := range r.summary.Files {
		f := &r.summary.Files[i].Change
		j, ok := byPath[f.Path]
		if !ok {
			j = len(r.changes)
			byPath[f.Path] = j
			r.changes = append(r.changes, Change{Path: f.Path})
		}
		ch := &r.changes[j]
		if f.Staged {
			ch.Staged, ch.StagedHunks = f, file.Hunks
		} else {
			ch.Unstaged, ch.UnstagedHunks, ch.UnstagedProblem = f, file.Hunks, file.Problem
		}
	}
	repo := r.repo
	repo.ScannedAt = time.Time{}
	h := sha256.New()
	if err := json.NewEncoder(h).Encode([]any{repo, r.branches, r.stashes, r.stashErr, r.operation, r.summary}); err != nil {
		return r, err
	}
	copy(r.digest[:], h.Sum(nil))
	return r, nil
}

func (c *Controller) choose(key app.RepoKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return errors.New("The controller is closed.")
	}
	if c.state.Busy != "" {
		return errors.New("Wait for the current operation to finish before switching repositories.")
	}
	for _, h := range c.state.Hosts {
		if key.HostID != h.Meta.ID {
			continue
		}
		for _, r := range h.Repos {
			if r.Path == key.Path || slices.ContainsFunc(r.Worktrees, func(w model.WorktreeInfo) bool { return w.Path == key.Path && !w.IsPrunable }) {
				c.selectLocked(key)
				return nil
			}
			if slices.ContainsFunc(r.Worktrees, func(w model.WorktreeInfo) bool { return w.Path == key.Path && w.IsPrunable }) {
				err := errors.New("This worktree is no longer available.")
				c.state.Error, c.state.ErrorDiagnosis = err.Error(), nil
				c.notify()
				return err
			}
		}
	}
	err := errors.New("Repository or worktree not found.")
	c.state.Error, c.state.ErrorDiagnosis = err.Error(), nil
	c.notify()
	return err
}

func (c *Controller) selectLocked(key app.RepoKey) {
	s := &c.state
	*s = State{Hosts: s.Hosts, Pinned: s.Pinned, Invitation: s.Invitation, Committed: s.Committed, Target: Target{Key: key}}
	c.service = c.mgr.ServicesForHost(key.HostID)
	c.pendingDeniedRetry = false
	c.retriedDeniedForSvc = false
	c.review = review{}
	c.graphReady = false
	c.historyRawSkip = 0
	c.reload()
}

// reload runs under mu. A fresh version revokes every pending confirmation.
func (c *Controller) reload() {
	c.invalidate()
	s := &c.state
	c.notify()
	svc := c.service
	if c.paused || c.ctx.Err() != nil || svc == nil {
		return
	}
	s.Loading = true
	c.readReview(false)
}

func (c *Controller) readReview(watch bool) {
	s := &c.state
	svc, id := c.service, c.watchID
	if c.readCancel != nil {
		c.readCancel()
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
	c.readCancel = cancel
	t := s.Target
	c.tasks.Go(func() {
		defer cancel()
		inspectCtx := ctx
		if watch {
			inspectCtx = workspace.WithSharedScanCache(gitexec.WithBackground(ctx))
		}
		r, err := inspect(inspectCtx, svc, t.Key.Path, checkScope{headMessage: true})
		c.mu.Lock()
		defer c.mu.Unlock()
		if s.Target != t || svc != c.service || id != c.watchID {
			return
		}
		if watch {
			if s.Busy != "" || (err == nil && r.digest == c.review.digest) {
				return
			}
			if err != nil || t.Head != r.repo.HeadSHA || t.Branch != r.repo.Branch {
				c.invalidate()
			} else {
				c.invalidateReview()
			}
		}
		s.Loading = false
		defer c.notify()
		if err != nil {
			if !watch && !c.retriedDeniedForSvc && remote.IsPermissionDenied(err) {
				if snap, ok := hostSnapshotByID(s.Hosts, t.Key.HostID); ok {
					if snap.ScanGen == 0 {
						c.pendingDeniedRetry = true
						s.Error, s.ErrorDiagnosis = err.Error(), nil
						return
					}
					if hostHasWorktreePath(snap, t.Key.Path) {
						c.retriedDeniedForSvc = true
						c.pendingDeniedRetry = false
						s.Error, s.ErrorDiagnosis = "", nil
						s.Loading = true
						c.readReview(false)
						return
					}
				}
			}
			setStateError(s, err)
			return
		}
		c.pendingDeniedRetry = false
		// Reuse an already displayed media diff across unrelated changes.
		// The same checkout and content are required. LFS must recheck presence.
		keepFile := s.Diff != nil && s.Presence == lfs.PresenceUnknown && t.Head == r.repo.HeadSHA && t.Branch == r.repo.Branch &&
			s.File.Commit == "" && r.sameFile(c.review, s.File)
		headChanged := t.Head != r.repo.HeadSHA || t.Branch != r.repo.Branch
		branchesChanged := !slices.Equal(c.review.branches, r.branches)
		c.review = r
		if headChanged {
			if c.headMsgCancel != nil {
				c.headMsgCancel()
			}
			c.headMsgID = c.next()
			c.clearDetail()
			if s.File.Commit != "" {
				c.loadFile(File{}, Options{})
			}
			s.Graph = nil
			s.More = false
			c.graphReady = false
			c.historyRawSkip = 0
		}
		s.Repo, s.Branches, s.Stashes, s.StashError, s.Changes, s.Operation = r.repo, r.branches, r.stashes, r.stashErr, r.changes, r.operation
		s.Target.Head, s.Target.Branch = r.repo.HeadSHA, r.repo.Branch
		s.Upstream = r.upstream
		s.HeadMessage, s.HeadMessageError = r.headMessage, r.headMessageErr
		s.Updated = time.Now()
		s.CanWrite = r.summary.Index != ""
		s.CanPush = s.CanWrite && r.push && !r.operation.InProgress && !r.operation.HasConflicts
		s.CanAmend = canAmendState(*s)
		switch {
		case s.CanPush:
			s.PushDisabledReason = ""
		case !s.CanWrite:
			s.PushDisabledReason = "Update Grove on your computer to verify files and the index."
		default:
			s.PushDisabledReason = r.pushDisabledReason
		}
		if r.summary.Index == "" {
			s.Error = "File edits disabled. Update Grove on your computer to verify files and the index."
		}
		if f := s.File; f.Path != "" && !keepFile {
			if f.Commit == "" && !hasFile(*s, f) {
				f.Staged = !f.Staged
				if !hasFile(*s, f) {
					f = File{}
				}
			}
			c.loadFile(f, s.Options)
		}
		needHistory := headChanged ||
			(branchesChanged && (!c.loadingGraph || !s.HistoryFilter.CurrentBranchOnly)) ||
			(s.Graph == nil && !c.graphReady && !c.loadingGraph && !watch)
		if needHistory {
			c.loadHistoryLocked(false)
		}
	})
}

func (r review) sameFile(old review, f File) bool {
	find := func(r review) diff.ReviewedFile {
		for _, v := range r.summary.Files {
			if v.Change.Path == f.Path && v.Change.Staged == f.Staged {
				return v
			}
		}
		return diff.ReviewedFile{}
	}
	a := find(r)
	return a.Digest != "" && a == find(old)
}

func hasFile(s State, f File) bool {
	if f.Path == "" {
		return false
	}
	if f.Commit != "" {
		return !f.Staged && s.Commit != nil && s.Commit.Hash == f.Commit && slices.ContainsFunc(s.CommitFiles, func(v model.FileChange) bool { return f.Path == v.Path })
	}
	return slices.ContainsFunc(s.Changes, func(v Change) bool {
		return f.Path == v.Path && ((f.Staged && v.Staged != nil) || (!f.Staged && v.Unstaged != nil))
	})
}

func (c *Controller) readable(t Target) bool {
	return c.ctx.Err() == nil && !c.paused && c.service != nil && c.service == c.mgr.ServicesForHost(t.Key.HostID) && t == c.state.Target && !c.state.Loading && c.state.Busy == ""
}

func (c *Controller) showFile(t Target, f File, o Options) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readable(t) || (f.Path != "" && !hasFile(c.state, f)) {
		return
	}
	if f.Path != "" && f.Commit == "" {
		c.clearDetail()
	}
	c.state.Error = ""
	c.loadFile(f, o)
}

func (c *Controller) loadFile(f File, o Options) {
	s := &c.state
	if c.fileCancel != nil {
		c.fileCancel()
	}
	c.fileID = c.next()
	s.Target.Version = c.next()
	o.Keys = slices.Clone(o.Keys)
	s.File, s.Options, s.Diff, s.Presence = f, o, nil, lfs.PresenceUnknown
	s.LoadingDiff = f.Path != ""
	c.notify()
	if f.Path == "" {
		return
	}
	svc, path, id := c.service, s.Target.Key.Path, c.fileID
	var knownStatus, knownOldPath string
	if f.Commit != "" {
		for _, fc := range s.CommitFiles {
			if fc.Path == f.Path {
				knownStatus, knownOldPath = fc.Status, fc.OldPath
				break
			}
		}
	}
	maxImageDim := 0
	if !o.Force {
		maxImageDim = mobilePreviewMaxImageDim
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.fileCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		opts := diff.DiffOptions{
			Staged:           f.Staged,
			Highlight:        true,
			Force:            o.Force,
			ContextLines:     o.ContextLines,
			IgnoreWhitespace: o.IgnoreWhitespace,
			SkipPixelDiff:    !o.PixelDiff,
			MaxImageDim:      maxImageDim,
			KnownStatus:      knownStatus,
			KnownOldPath:     knownOldPath,
			TableDiffOptions: diff.TableDiffOptions{
				Format:      o.Format,
				Keys:        o.Keys,
				AlignByRow:  o.AlignByRow,
				ChangedOnly: !o.AllTableRows,
			},
		}
		var d model.FileDiff
		var err error
		presence := lfs.PresenceUnknown
		if f.Commit != "" {
			d, err = svc.History.GetCommitFileDiff(ctx, path, f.Commit, f.Path, opts)
		} else {
			d, err = svc.Diff.GetFileDiff(ctx, path, f.Path, opts)
			if _, _, ok := lfs.ParseDiffPointers(d); err == nil && ok {
				presence = svc.LFS.CheckDiffPresence(ctx, path, d)
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.fileID != id {
			return
		}
		s.LoadingDiff = false
		if err != nil {
			s.Error = err.Error()
		} else if d.Path != f.Path {
			s.Error = errStale.Error()
		} else {
			s.Diff, s.Presence = &d, presence
		}
		c.notify()
	})
}

func (c *Controller) refreshHeadMessage(t Target) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if !c.readable(t) || t.Head == "" {
		return
	}
	if c.headMsgCancel != nil {
		c.headMsgCancel()
	}
	c.headMsgID = c.next()
	id, svc := c.headMsgID, c.service
	s.HeadMessageError = ""
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.headMsgCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		var msg, msgErr string
		if svc.History == nil {
			msgErr = "History unavailable. Could not load the HEAD commit message."
		} else if item, err := svc.History.GetCommitDetail(ctx, t.Key.Path, t.Head); err != nil {
			msgErr = err.Error()
		} else if item.Hash != t.Head {
			msgErr = errStale.Error()
		} else {
			msg = formatCommitMessage(item)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.headMsgID || s.Target != t || svc != c.service {
			return
		}
		if msgErr != "" {
			s.HeadMessage, s.HeadMessageError = "", msgErr
		} else {
			s.HeadMessage, s.HeadMessageError = msg, ""
		}
		c.notify()
	})
}

func isHexSHAQuery(q string) bool {
	return len(q) >= 4 && len(q) <= 40 && strings.Trim(q, "0123456789abcdefABCDEF") == ""
}

func filterReachableSHA(ctx context.Context, svc *app.Services, repoPath, headSHA string, query history.CommitQuery, page []model.CommitItem) ([]model.CommitItem, error) {
	hex := strings.ToLower(strings.TrimSpace(query.Search))
	out := make([]model.CommitItem, 0, len(page))
	for _, item := range page {
		if item.Hash == headSHA || !strings.HasPrefix(strings.ToLower(item.Hash), hex) {
			out = append(out, item)
			continue
		}
		probe := history.CommitQuery{
			Ref:         query.Ref,
			AllBranches: false,
			Author:      item.Email,
			Limit:       200,
		}
		if sub := strings.TrimSpace(item.Subject); sub != "" && !isHexSHAQuery(sub) {
			probe.Search = sub
		}
		reachable := false
		for {
			found, err := svc.History.ListCommits(ctx, repoPath, probe)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(found, func(c model.CommitItem) bool { return c.Hash == item.Hash }) {
				reachable = true
				break
			}
			if len(found) < probe.Limit {
				break
			}
			probe.Skip += len(found)
		}
		if reachable {
			out = append(out, item)
		}
	}
	return out, nil
}

func (c *Controller) history(t Target, more bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readable(t) || more && (c.state.LoadingHistory || c.loadingGraph || !c.graphReady || !c.state.More) {
		return
	}
	c.state.Error = ""
	c.loadHistoryLocked(more)
}

func (c *Controller) filterHistory(t Target, filter HistoryFilter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readable(t) {
		return
	}
	c.state.HistoryFilter = filter
	c.state.Graph = nil
	c.state.More = false
	c.state.Error = ""
	c.graphReady = false
	c.historyRawSkip = 0
	c.loadHistoryLocked(false)
}

func (c *Controller) loadHistoryLocked(more bool) {
	s := &c.state
	if c.paused || c.ctx.Err() != nil || c.service == nil || s.Target.Key.Path == "" {
		return
	}
	if more && (s.LoadingHistory || c.loadingGraph || !c.graphReady || !s.More) {
		return
	}
	if c.historyCancel != nil {
		c.historyCancel()
	}
	prev := s.Graph
	rawSkip := c.historyRawSkip
	if !more {
		prev = nil
		rawSkip = 0
		s.More = false
		c.graphReady = false
		c.historyRawSkip = 0
	}
	filter := s.HistoryFilter
	t := s.Target
	detached := s.Repo.Detached
	c.historyID = c.next()
	id, svc := c.historyID, c.service
	c.loadingGraph = true
	s.LoadingHistory = true
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.historyCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		query := history.CommitQuery{
			Limit:       201,
			Skip:        rawSkip,
			Search:      strings.TrimSpace(filter.Search),
			AllBranches: !filter.CurrentBranchOnly,
		}
		if filter.CurrentBranchOnly && !detached && t.Branch != "" && t.Head != "" {
			query.Ref = "refs/heads/" + t.Branch
		}
		page, err := svc.History.ListCommits(ctx, t.Key.Path, query)
		hasMore := err == nil && len(page) > 200
		rawPageLen := 0
		if err == nil {
			page = page[:min(200, len(page))]
			rawPageLen = len(page)
			if filter.CurrentBranchOnly && isHexSHAQuery(query.Search) && len(page) > 0 {
				page, err = filterReachableSHA(ctx, svc, t.Key.Path, t.Head, query, page)
			}
		}
		var items []model.CommitItem
		if err == nil {
			items = slices.Concat(prev, page)
			if items == nil {
				items = []model.CommitItem{}
			}
			if query.Filtered() {
				history.BuildGraphFiltered(items, t.Head)
			} else {
				history.BuildGraph(items, t.Head)
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.historyID {
			return
		}
		c.loadingGraph = false
		s.LoadingHistory = c.loadingDetail
		if err != nil {
			if s.Busy == "" {
				s.Error = err.Error()
			}
		} else {
			s.Graph, s.More = items, hasMore
			c.historyRawSkip = rawSkip + rawPageLen
			c.graphReady = true
		}
		c.notify()
	})
}

func (c *Controller) clearDetail() {
	if c.detailCancel != nil {
		c.detailCancel()
	}
	c.detailID = c.next()
	c.loadingDetail = false
	c.state.Commit, c.state.CommitFiles = nil, nil
	c.state.LoadingCommitSHA = ""
	c.state.LoadingHistory = c.loadingGraph
}

func (c *Controller) detail(t Target, hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if !c.readable(t) || hash != "" && !slices.ContainsFunc(s.Graph, func(item model.CommitItem) bool { return item.Hash == hash }) {
		return
	}
	c.clearDetail()
	s.Error, s.ErrorDiagnosis = "", nil
	id, svc := c.detailID, c.service
	c.loadingDetail = hash != ""
	s.LoadingCommitSHA = hash
	s.LoadingHistory = c.loadingGraph || c.loadingDetail
	c.loadFile(File{}, Options{})
	if hash == "" {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.detailCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		item, err := svc.History.GetCommitDetail(ctx, t.Key.Path, hash)
		var files []model.FileChange

		if err == nil {
			files, err = svc.History.GetCommitFiles(ctx, t.Key.Path, hash)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.detailID {
			return
		}
		c.loadingDetail = false
		s.LoadingCommitSHA = ""
		s.LoadingHistory = c.loadingGraph
		if err != nil {
			setStateError(s, err)
		} else if item.Hash != hash {
			s.Error, s.ErrorDiagnosis = errStale.Error(), nil
		} else {
			s.Commit, s.CommitFiles = &item, files
		}
		c.notify()
	})
}

func (c *Controller) checkConflicts(t Target, req model.ConflictCheckRequest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if c.conflictCancel != nil {
		c.conflictCancel()
	}
	c.conflictID = c.next()
	if req.Kind == "" || !c.readable(t) || c.service == nil || c.service.Branch == nil {
		s.ConflictCheckRequest, s.ConflictCheck, s.ConflictCheckLoading = nil, nil, false
		c.notify()
		return
	}
	reqCopy := req
	s.ConflictCheckRequest = &reqCopy
	s.ConflictCheck = nil
	s.ConflictCheckLoading = true
	id, svc := c.conflictID, c.service
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	c.conflictCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		res, err := svc.Branch.CheckConflicts(ctx, t.Key.Path, reqCopy)
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.conflictID {
			return
		}
		s.ConflictCheckLoading = false
		if err == nil {
			resCopy := res
			s.ConflictCheck = &resCopy
		}
		c.notify()
	})
}
