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
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

var errStale = errors.New("目标或改动已变化，请重新审阅")

const mobilePreviewMaxImageDim = 1280

type review struct {
	repo      model.RepoSummary
	changes   []Change
	branches  []model.BranchInfo
	operation model.RepoOperationState
	upstream  string
	push      bool
	digest    [32]byte
	summary   diff.Review
}

func inspect(ctx context.Context, svc *app.Services, path string, scope checkScope) (review, error) {
	var r review

	g, child := errgroup.WithContext(ctx)
	g.Go(func() error { var err error; r.repo, err = svc.Workspace.RefreshRepo(child, path); return err })
	g.Go(func() error { var err error; r.operation, err = svc.Branch.OperationState(child, path); return err })
	g.Go(func() error { var err error; r.branches, err = svc.Branch.ListBranches(child, path); return err })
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
	for _, b := range r.branches {
		if b.IsCurrent {
			if b.FullRef != "refs/heads/"+r.repo.Branch || !strings.HasPrefix(r.repo.HeadSHA, b.HeadSHA) {
				return r, errStale
			}
			r.upstream = b.Upstream
			r.push = b.UpstreamRef == "refs/remotes/origin/"+r.repo.Branch && r.repo.Behind == 0 && b.Behind == 0 &&
				slices.ContainsFunc(r.branches, func(ref model.BranchInfo) bool { return ref.FullRef == b.UpstreamRef })
		}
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
			ch.Unstaged, ch.UnstagedHunks = f, file.Hunks
		}
	}
	repo := r.repo
	repo.ScannedAt = time.Time{}
	h := sha256.New()
	if err := json.NewEncoder(h).Encode([]any{repo, r.branches, r.operation, r.summary}); err != nil {
		return r, err
	}
	copy(r.digest[:], h.Sum(nil))
	return r, nil
}

func (c *Controller) choose(key app.RepoKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil || c.state.Busy != "" {
		return
	}
	for _, h := range c.state.Hosts {
		if key.HostID != h.Meta.ID {
			continue
		}
		for _, r := range h.Repos {
			if r.Path == key.Path || slices.ContainsFunc(r.Worktrees, func(w model.WorktreeInfo) bool { return w.Path == key.Path && !w.IsPrunable }) {
				c.selectLocked(key)
				return
			}
		}
	}
}

func (c *Controller) selectLocked(key app.RepoKey) {
	s := &c.state
	*s = State{Hosts: s.Hosts, Pinned: s.Pinned, Invitation: s.Invitation, Committed: s.Committed, Target: Target{Key: key}}
	c.service = c.mgr.ServicesForHost(key.HostID)
	c.review = review{}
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
		r, err := inspect(ctx, svc, t.Key.Path, checkScope{})
		c.mu.Lock()
		defer c.mu.Unlock()
		if s.Target != t || svc != c.service || id != c.watchID {
			return
		}
		if watch {
			if s.Busy != "" || (err == nil && r.digest == c.review.digest) {
				return
			}
			c.invalidate()
		}
		s.Loading = false
		defer c.notify()
		if err != nil {
			s.Error = err.Error()
			return
		}
		// Reuse an already displayed media diff across unrelated changes.
		// The same checkout and content are required. LFS must recheck presence.
		keepFile := s.Diff != nil && s.Presence == lfs.PresenceUnknown && t.Head == r.repo.HeadSHA && t.Branch == r.repo.Branch &&
			s.File.Commit == "" && r.sameFile(c.review, s.File)
		c.review = r
		if t.Head != r.repo.HeadSHA || t.Branch != r.repo.Branch {
			c.clearDetail()
			if s.File.Commit != "" {
				c.loadFile(File{}, Options{})
			}
			s.Graph = nil
			s.More = false
		}
		s.Repo, s.Branches, s.Changes, s.Operation = r.repo, r.branches, r.changes, r.operation
		s.Target.Head, s.Target.Branch = r.repo.HeadSHA, r.repo.Branch
		s.Upstream = r.upstream
		s.Updated = time.Now()
		s.CanWrite = true
		s.CanPush = s.CanWrite && r.push && !r.operation.InProgress && !r.operation.HasConflicts
		if r.summary.Index == "" {
			s.Error = "请升级桌面端以核对文件和暂存区，文件写入已禁用"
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
	} else {
		for _, ch := range s.Changes {
			if ch.Path == f.Path {
				fc := ch.Unstaged
				if f.Staged {
					fc = ch.Staged
				}
				if fc != nil {
					knownStatus, knownOldPath = fc.Status, fc.OldPath
				}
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

func (c *Controller) history(t Target, more bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if !c.readable(t) || s.LoadingHistory || more && !s.More {
		return
	}
	s.Error = ""
	prev := s.Graph
	if !more {
		prev = nil
	}
	c.historyID = c.next()
	id, svc := c.historyID, c.service
	s.LoadingHistory = true
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.historyCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		page, err := svc.History.ListCommits(ctx, t.Key.Path, history.CommitQuery{Limit: 201, Skip: len(prev), AllBranches: true})
		items := slices.Concat(prev, page[:min(200, len(page))])
		history.BuildGraph(items, t.Head)
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.historyID {
			return
		}
		s.LoadingHistory = false
		if err != nil {
			s.Error = err.Error()
		} else {
			s.Graph, s.More = items, len(page) > 200
		}
		c.notify()
	})
}

func (c *Controller) clearDetail() {
	if c.historyCancel != nil {
		c.historyCancel()
	}
	c.historyID = c.next()
	c.state.Commit, c.state.CommitFiles, c.state.LoadingHistory = nil, nil, false
}

func (c *Controller) detail(t Target, hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if !c.readable(t) || hash != "" && !slices.ContainsFunc(s.Graph, func(item model.CommitItem) bool { return item.Hash == hash }) {
		return
	}
	c.clearDetail()
	s.Error = ""
	id, svc := c.historyID, c.service
	s.LoadingHistory = hash != ""
	c.loadFile(File{}, Options{})
	if hash == "" {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	c.historyCancel = cancel
	c.tasks.Go(func() {
		defer cancel()
		item, err := svc.History.GetCommitDetail(ctx, t.Key.Path, hash)
		var files []model.FileChange

		if err == nil {
			files, err = svc.History.GetCommitFiles(ctx, t.Key.Path, hash)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if id != c.historyID {
			return
		}
		s.LoadingHistory = false
		if err != nil {
			s.Error = err.Error()
		} else if item.Hash != hash {
			s.Error = errStale.Error()
		} else {
			s.Commit, s.CommitFiles = &item, files
		}
		c.notify()
	})
}
