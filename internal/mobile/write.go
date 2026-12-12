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
		Select: c.choose, RefreshHeadMessage: c.refreshHeadMessage, ShowFile: c.showFile, History: c.history, FilterHistory: c.filterHistory, Detail: c.detail,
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
		PullFF: func(t Target) { c.pull(t, model.PullFFOnly) },
		Pull:   c.pull,
		Continue: func(t Target) {
			c.write(t, "Continue", func(w write) error {
				if !w.Operation.InProgress || w.Operation.HasConflicts {
					return errors.New("没有可继续的操作，或仍有冲突")
				}
				_, err := w.svc.Branch.ContinueOperation(w.ctx, w.path)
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
		LFSPull: c.lfsPull,
		Switch: func(t Target, name string) {
			c.write(t, "Switch", func(w write) error {
				target, err := w.validateSwitchTarget(name)
				if err != nil {
					return err
				}
				if len(w.Changes) > 0 {
					return errors.New("工作树有未提交改动，请先储藏或提交后再切换分支")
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
	reason := "无法读取完整内容"
	switch f.Problem {
	case "binary":
		reason = "二进制文件无法完整预览"
	case "truncated":
		reason = "文件过大或差异已截断"
	case "media":
		reason = "无法解析图片或表格"
	}
	return fmt.Errorf("%s，已取消操作：%s", reason, f.Change.Path)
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
		return fmt.Errorf("无法确认中止操作不会覆盖未跟踪文件，请先备份并移走：%s", f.Change.Path)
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
				return fmt.Errorf("未跟踪文件与待恢复路径重叠，已取消中止操作：%s", f.Change.Path)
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
			return errors.New("无法核对工作树，请升级桌面端后再移除")
		}
		return scope.verifyWorktree(a, b)
	}
	if seen.summary.Index == "" || fresh.summary.Index == "" {
		return errors.New("无法核对文件和暂存区，请升级桌面端")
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
		s.Error = errStale.Error()
		c.notify()
		return
	}
	if (s.Operation.InProgress || s.Operation.HasConflicts) && name != "Continue" && name != "Abort" && name != "Stage" {
		s.Error = "请先处理正在进行的 Git 操作"
		c.notify()
		return
	}
	svc, seen, prior := c.service, *s, c.review
	s.Busy, s.Error, s.Notice = name, "", ""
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
			s.Error = err.Error()
		} else if s.Notice == "" {
			s.Notice = name + " 已完成"
		}
		c.reload()
	})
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
		if f.Status == "U" || f.Path == "." || !fs.ValidPath(f.Path) || f.Path != ch.Path {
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
			return errors.New("没有符合条件的文件")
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
		return errors.New("只能丢弃未暂存或未跟踪的文件改动")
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
		return errors.New("需要未落后且同名的 origin 上游分支或可发布到 origin")
	}
	_, err := w.svc.Diff.Push(w.ctx, w.path, diff.PushOptions{Remote: "origin", Branch: w.Target.Branch, SetUpstream: w.Upstream == ""})
	return err
}

func (c *Controller) pull(t Target, strategy model.PullStrategy) {
	c.write(t, "Pull", func(w write) error {
		switch strategy {
		case model.PullFFOnly, model.PullRebase, model.PullMerge:
		default:
			return fmt.Errorf("不支持的拉取策略：%q", strategy)
		}
		if w.Upstream == "" || len(w.Changes) > 0 {
			if strategy == model.PullFFOnly {
				return errors.New("快进拉取需要干净的工作树和上游分支")
			}
			return errors.New("拉取需要干净的工作树和上游分支")
		}
		_, err := w.svc.Branch.Pull(w.ctx, w.path, strategy)
		return err
	})
}

func (c *Controller) commit(t Target, message string, amend, push bool) {
	c.writeScoped(t, "Commit", checkScope{files: diff.ReviewOptions{StagedOnly: true}}, func(w write) error {
		if w.Repo.Detached || t.Branch == "" || push && !w.CanPush {
			return errors.New("无法在当前分支提交或推送")
		}
		if !amend && (strings.TrimSpace(message) == "" || !slices.ContainsFunc(w.Changes, func(ch Change) bool { return ch.Staged != nil })) {
			return errors.New("需要提交说明和暂存内容")
		}
		if amend && (push || !w.CanAmend) {
			return errors.New("仅可修改尚未推送的提交，需单独推送")
		}
		hash, err := w.svc.Diff.Commit(w.ctx, w.path, diff.CommitOptions{Message: message, Amend: amend})
		if err != nil {
			if w.ctx.Err() != nil {
				return errors.New("提交结果尚未确认，请恢复连接后核对历史，勿重复提交")
			}
			return err
		}
		if hash == "" {
			return errors.New("远端未返回提交 ID，请刷新确认")
		}
		c.mu.Lock()
		c.state.Committed = &t
		c.state.Notice = "已提交 " + hash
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
			return errors.New("提交已成功，分支状态无法核对，未推送")
		}
		if err := w.push(); err != nil {
			if w.ctx.Err() != nil {
				return errors.New("提交已成功，推送结果尚未确认，请刷新核对")
			}
			return fmt.Errorf("提交已成功，推送失败：%w", err)
		}
		c.mu.Lock()
		c.state.Notice = "已提交并推送 " + hash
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
		return "", errors.New("目标分支无效")
	}
	if b, ok := w.findLocalBranch(name); ok {
		local := app.CheckoutLocalName(b)
		if b.IsCurrent {
			return "", errors.New("当前已在该分支")
		}
		if held := app.FindBranchWorktree(w.Repo.Worktrees, local, w.path); held != "" {
			return "", fmt.Errorf("分支 %s 已在工作树 %s 检出", local, held)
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
				return "", errors.New("远端分支名称无效")
			}
			if held := app.FindBranchWorktree(w.Repo.Worktrees, local, w.path); held != "" {
				return "", fmt.Errorf("分支 %s 已在工作树 %s 检出", local, held)
			}
			for _, lb := range w.Branches {
				if !lb.IsRemote && app.CheckoutLocalName(lb) == local {
					if lb.IsCurrent {
						return "", errors.New("当前已在该分支")
					}
					return "", fmt.Errorf("本地已存在同名分支 %s", local)
				}
			}
			return b.FullRef, nil
		}
	}
	return "", errors.New("未找到可切换的目标分支")
}

func (c *Controller) stashAndSwitch(t Target, branch string) {
	c.write(t, "Stash & Switch", func(w write) error {
		target, err := w.validateSwitchTarget(branch)
		if err != nil {
			return err
		}
		_, err = w.svc.Branch.StashAndSwitch(w.ctx, w.path, target, false)
		return err
	})
}

func (c *Controller) saveStash(t Target, message string, includeUntracked bool) {
	c.write(t, "Save Stash", func(w write) error {
		if w.svc.Stash == nil {
			return errors.ErrUnsupported
		}
		if len(w.Changes) == 0 {
			return errors.New("没有可储藏的改动")
		}
		if !includeUntracked && !slices.ContainsFunc(w.Changes, func(ch Change) bool {
			return ch.Staged != nil || (ch.Unstaged != nil && ch.Unstaged.Status != "?" && ch.Unstaged.Status != "??")
		}) {
			return errors.New("没有可储藏的已跟踪改动")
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
	c.writeScoped(t, "Pop Stash", checkScope{stashRef: ref}, func(w write) error {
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
			return errors.New("需要分支名称和起始提交")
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
			return errors.New("工作树有未提交改动，请先储藏或提交后再检出提交")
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
			return errors.New("工作树有未提交改动，请先储藏或提交后再遴选提交")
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
			return errors.New("工作树有未提交改动，请先储藏或提交后再撤销提交")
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
		return errors.New("只能安全移除其他干净、未锁定且绑定分支的工作树")
	})
}

func (c *Controller) lfsPull(t Target, path string) {
	c.writeScoped(t, "LFS Pull", checkScope{files: diff.ReviewOptions{Path: path}}, func(w write) error {
		if w.Presence != lfs.PresencePointer || w.File.Path != path || path == "" || strings.ContainsAny(path, "*?[],!\\") {
			return errors.New("需要单个可下载的 LFS 指针")
		}
		if _, err := w.svc.LFS.Pull(w.ctx, w.path, path); err != nil {
			return err
		}
		if w.Diff == nil || w.svc.LFS.CheckDiffPresence(w.ctx, w.path, *w.Diff) != lfs.PresenceDownloaded {
			return errors.New("LFS 尚未确认下载完成，请刷新核对")
		}
		return nil
	})
}
