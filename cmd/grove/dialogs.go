package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/worktree"
)

type dialog struct {
	tablePicker                       *tablePicker
	kind, title, description, context string
	hostID, repoPath, target, ref     string
	err                               error
	loading, destructive, warning     bool
	index, field                      int
	fields                            []inputField
	toggles                           []dialogToggle
	parent                            *dialog
	submit                            func(*dialog) tea.Cmd
	newFrom                           func() tea.Cmd

	trees          []model.WorktreeInfo
	tree           model.WorktreeInfo
	branches       []model.BranchInfo
	report         model.HealthReport
	options        model.MaintenanceOptions
	results, paths []string
	batchTargets   []batchHostTarget
	remoteRoots    []string
	rootField      int
	rootCursor     int
	lfs            model.LFSStatus
	lfsFiles       []model.LFSFile
	lfsLocks       []model.LFSLock
	locks          bool
	loadID         int
	flow           model.GitFlowConfig
	flowKind       model.GitFlowKind
	flowName       string
	settings        *settingsState
	askPass         *askPassState
	sshConsent      *sshConsentState
	push            *pushDialogState
	query           string
	conflictKind    model.ConflictCheckKind
	conflictLoading bool
	conflictResult  *model.ConflictCheckResult
}

type pushDialogState struct {
	branches    []model.BranchInfo
	branchIdx   int
	targets     []groveapp.PushTarget
	targetIdx   int
	pushAllTags bool
	forcePush   bool
	row         int
}

type inputField struct {
	label, value string
	secret       bool
}
type dialogToggle struct {
	label, key string
	checked    bool
}
type worktreesMsg struct {
	origin *dialog
	trees  []model.WorktreeInfo
	err    error
}
type healthMsg struct {
	origin *dialog
	report model.HealthReport
	err    error
}
type lfsDialogMsg struct {
	origin *dialog
	id     int
	locks  bool
	status model.LFSStatus
	files  []model.LFSFile
	items  []model.LFSLock
	err    error
}
type checkoutMsg struct {
	origin            *dialog
	ref, name, target string
	branch            model.BranchInfo
	plan              groveapp.CheckoutPlan
	tree              model.WorktreeInfo
	dirty             int
	err               error
}
type conflictCheckMsg struct {
	origin *dialog
	result model.ConflictCheckResult
	err    error
}

func (m *app) startDialogConflictCheck(d *dialog, kind model.ConflictCheckKind, check func(context.Context) (model.ConflictCheckResult, error)) tea.Cmd {
	if d == nil || check == nil {
		return nil
	}
	d.conflictKind = kind
	d.conflictLoading = true
	d.conflictResult = nil
	ctx := m.ctx
	return func() tea.Msg {
		res, err := check(ctx)
		return conflictCheckMsg{origin: d, result: res, err: err}
	}
}

func (m *app) openWorktrees(row repoRow) tea.Cmd {
	hid := row.effectiveHostID()
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Worktree == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	d := &dialog{kind: "worktrees", hostID: hid, repoPath: row.repoPath(), target: row.target(), loading: true}
	m.dialog = d
	ctx, wtSvc, path := m.ctx, svc.Worktree, d.repoPath
	return func() tea.Msg {
		trees, err := wtSvc.List(ctx, path)
		return worktreesMsg{d, trees, err}
	}
}

func (d *dialog) loadTrees(trees []model.WorktreeInfo, err error) {
	d.loading, d.trees, d.err = false, trees, err
	if i := slices.IndexFunc(trees, func(t model.WorktreeInfo) bool { return t.Path == d.target }); i >= 0 {
		d.index = i
	}
}

func (m *app) openHealth(path string) tea.Cmd {
	hid := m.activeHostID()
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Health == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	d := &dialog{kind: "health", hostID: hid, repoPath: path, loading: true, options: defaultMaintenance()}
	m.dialog = d
	ctx, healthSvc := gitexec.WithBackground(m.ctx), svc.Health
	return func() tea.Msg {
		report, err := healthSvc.CheckRepo(ctx, path)
		return healthMsg{d, report, err}
	}
}

type maintenanceChoice struct {
	label string
	value *bool
}

func (d *dialog) maintenanceChoices() []maintenanceChoice {
	o := &d.options
	return []maintenanceChoice{
		{"Prune LFS", &o.PruneLFS}, {"Prune worktrees", &o.PruneWorktrees}, {"Clean agent refs", &o.CleanAgentRefs},
		{"Pack refs and write commit graph", &o.PackRefs}, {"Enable performance config", &o.EnablePerfConfig},
		{"Automatic GC", &o.GC}, {"Dry run", &o.DryRun},
	}
}

func (m *app) maintain(d *dialog) tea.Cmd {
	activeSvc := m.servicesForHost(d.hostID)
	if activeSvc == nil || activeSvc.Health == nil {
		d.err = errors.New("host is offline")
		return nil
	}
	opts, path, svc := d.options, d.repoPath, activeSvc.Health
	if !opts.PruneLFS && !opts.PruneWorktrees && !opts.CleanAgentRefs && !opts.PackRefs && !opts.EnablePerfConfig && !opts.GC {
		d.err = errors.New("Select at least one maintenance action")
		return nil
	}
	run := func(ctx context.Context) ([]string, error) {
		result, err := svc.RunMaintenance(ctx, path, opts)
		return maintenanceLines(result), err
	}
	if opts.DryRun {
		m.busy = "Previewing maintenance…"
		ctx := m.ctx
		return func() tea.Msg { lines, err := run(ctx); return actionMsg{hostID: d.hostID, origin: d, lines: lines, err: err} }
	}
	return m.mutateHost(d.hostID, path, "Running maintenance…", d, run)
}

func (d *dialog) finish(msg actionMsg) {
	d.err = msg.err
	if errors.Is(msg.err, branch.ErrBranchNotMerged) && d.kind == "delete-branch" {
		d.description = "This branch is not fully merged. Force delete can make commits unreachable."
		if _, hasForce := d.toggleChecked("F"); !hasForce {
			d.toggles = append([]dialogToggle{{"Force delete unmerged branch (-D)", "F", false}}, d.toggles...)
		}
		return
	}
	if errors.Is(msg.err, worktree.ErrWorktreeDirty) && d.kind == "remove-tree" {
		d.tree.IsDirty = true
		d.description = "This worktree contains uncommitted changes. Force removal discards them."
		d.toggles[0].checked = false
		return
	}
	if msg.err != nil && len(msg.lines) == 0 {
		return
	}
	d.kind, d.results, d.index = "results", msg.lines, 0
	d.warning, d.destructive = false, false
}

func (m *app) openConfirm(title, description string, destructive bool, option string, run func(context.Context, bool) (string, error)) {
	d := &dialog{kind: "confirm", title: title, description: description, destructive: destructive}
	if option != "" {
		d.toggles = []dialogToggle{{option, "tab", false}}
	}
	d.submit = func(d *dialog) tea.Cmd {
		on := d.checked(0)
		return m.repoAction(title+"…", d, func(ctx context.Context) (string, error) { return run(ctx, on) })
	}
	m.dialog = d
}

func (d *dialog) checked(i int) bool { return i < len(d.toggles) && d.toggles[i].checked }
func (d *dialog) toggleChecked(key string) (bool, bool) {
	for _, t := range d.toggles {
		if t.key == key {
			return t.checked, true
		}
	}
	return false, false
}
func (d *dialog) value(i int) string { return strings.TrimSpace(d.fields[i].value) }
func (d *dialog) require(i int) bool {
	if d.value(i) != "" {
		return true
	}
	d.err = fmt.Errorf("Enter %s", strings.ToLower(d.fields[i].label))
	return false
}

func stagedTally(files []model.FileChange) (staged, added, removed int) {
	for _, f := range files {
		if f.Staged {
			staged++
			added += f.Additions
			removed += f.Deletions
		}
	}
	return
}

func (m *app) openCommit(amend bool) tea.Cmd {
	hid := m.activeHostID()
	activeSvc := m.servicesForHost(hid)
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	staged, added, removed := stagedTally(m.data.changes)
	d := &dialog{kind: "commit", title: "Commit Changes", hostID: hid, target: m.active.target(),
		context: fmt.Sprintf("%s · %d staged (+%d −%d)", m.data.branch, staged, added, removed),
		fields:  []inputField{{label: "Subject"}, {label: "Description"}},
		toggles: []dialogToggle{{"Amend previous commit", "ctrl+a", amend}},
	}
	d.submit = func(d *dialog) tea.Cmd {
		return m.submitCommit(d, staged, false)
	}
	m.dialog = d
	if amend {
		ctx, svc, path := gitexec.WithBackground(m.ctx), activeSvc.History, d.target
		return func() tea.Msg {
			c, err := svc.GetCommitDetail(ctx, path, "HEAD")
			return amendSubjectMsg{d, c.Subject, c.Body, err}
		}
	}
	return nil
}

func (m *app) submitCommit(d *dialog, staged int, push bool) tea.Cmd {
	if staged == 0 && !d.checked(0) {
		d.err = errors.New("Stage changes before committing")
		return nil
	}
	if !d.require(0) {
		return nil
	}
	activeSvc := m.servicesForHost(d.hostID)
	if activeSvc == nil || activeSvc.Diff == nil {
		d.err = errors.New("host is offline")
		return nil
	}
	message := groveapp.FormatCommitMessage(d.value(0), d.value(1))
	opts := diff.CommitOptions{Message: message, Amend: d.checked(0)}
	svc, path, branches := activeSvc.Diff, d.target, m.data.branches
	label := "Committing…"
	if push {
		label = "Committing and pushing…"
	}
	return m.repoAction(label, d, func(ctx context.Context) (string, error) {
		hash, err := svc.Commit(ctx, path, opts)
		if err != nil {
			return "", err
		}
		notice := "Committed " + shortSHA(hash)
		if push {
			if _, err := svc.Push(ctx, path, diffPushOptions(branches)); err != nil {
				return notice, err
			}
			notice += " · pushed"
		}
		return notice, nil
	})
}

func (m *app) openStash(file string) {
	d := &dialog{kind: "form", title: "Save Stash", context: "All local changes",
		fields: []inputField{{label: "Message (optional)"}}, toggles: []dialogToggle{{"Include untracked (-u)", "tab", false}}}
	if file != "" {
		d.context = "File: " + file
	}
	for _, f := range m.data.changes {
		if f.Path == file && f.Status == "?" {
			d.toggles[0].checked = true
			break
		}
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return
	}
	svc, target := activeSvc.Stash, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		opts := stash.SaveOptions{Message: d.value(0), IncludeUntracked: d.checked(0)}
		if file != "" {
			opts.Paths = []string{file}
		}
		return m.repoAction("Saving stash…", d, func(ctx context.Context) (string, error) { return svc.Save(ctx, target, opts) })
	}
	m.dialog = d
}

func (m *app) newBranch(ref, name string) tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	ref = defaultText(ref, "HEAD")
	d := &dialog{kind: "form", title: "New Branch", context: "from " + defaultText(name, "HEAD"),
		fields: []inputField{{label: "Branch"}}, toggles: []dialogToggle{{"Checkout new branch", "tab", true}}}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	svc, target := activeSvc.Branch, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		if !d.require(0) {
			return nil
		}
		branchName, checkout := d.value(0), d.checked(0)
		return m.branchAction("Creating branch…", d, func(ctx context.Context) (model.BranchOpResult, error) {
			return svc.CreateBranch(ctx, target, branchName, ref, checkout)
		})
	}
	m.dialog = d
	return nil
}

func (m *app) newTag(ref, name string) tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	ref = defaultText(ref, "HEAD")
	pushDefault := m.cfg != nil && m.cfg.UI.CreateTagPush
	d := &dialog{kind: "tag", title: "Create Tag", context: "at " + defaultText(name, "HEAD"),
		fields:  []inputField{{label: "Tag"}, {label: "Message (optional)"}},
		toggles: []dialogToggle{{"Push tag to origin", "tab", pushDefault}}}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	svc, target := activeSvc.Branch, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		if !d.require(0) {
			return nil
		}
		tag, msg, push := d.value(0), d.value(1), d.checked(0)
		return tea.Batch(m.rememberCreateTagPush(push), m.repoAction("Creating tag…", d, func(ctx context.Context) (string, error) {
			if _, err := svc.CreateTag(ctx, target, tag, ref, msg); err != nil {
				return "", err
			}
			notice := "Created " + tag
			if push {
				if _, err := svc.PushTag(ctx, target, tag); err != nil {
					return notice, err
				}
				notice += " · pushed to origin"
			}
			return notice, nil
		}))
	}
	m.dialog = d
	return nil
}

func (m *app) checkoutCommit(c model.CommitItem) tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	plan := groveapp.PlanCommitCheckout(m.data.branches, m.data.branch, c)
	if len(plan.Candidates) == 0 && plan.CurrentBranch != "" {
		m.setNotice(fmt.Sprintf("Already on '%s'.", plan.CurrentBranch), nil)
		return nil
	}
	if len(plan.Candidates) == 0 {
		return m.checkoutDetached(c.Hash, c.ShortHash+" · "+c.Subject, "Commit")
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	m.dialog = &dialog{
		kind:        "checkout-commit",
		title:       "Checkout Branch",
		context:     c.ShortHash,
		description: c.ShortHash + " · " + c.Subject,
		ref:         c.Hash,
		branches:    plan.Candidates,
		newFrom:     func() tea.Cmd { return m.newBranch(c.Hash, c.ShortHash) },
	}
	return nil
}

func (m *app) checkoutDetached(ref, name, kind string) tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	svc, target := activeSvc.Branch, m.active.target()
	m.openConfirm("Checkout "+kind, name+" · Checks out detached HEAD.", false, "", func(ctx context.Context, _ bool) (string, error) {
		r, err := svc.CheckoutCommit(ctx, target, ref)
		return r.Output, err
	})
	m.dialog.newFrom = func() tea.Cmd { return m.newBranch(ref, name) }
	return nil
}

func (m *app) checkoutBranch(r refRow) tea.Cmd {
	if m.guardOperation() || r.branch.IsCurrent {
		return nil
	}
	targetBranch := r.branch
	if targetBranch.FullRef == "" {
		targetBranch.FullRef = r.ref
	}
	local := groveapp.CheckoutLocalName(targetBranch)
	ref := r.ref
	if targetBranch.IsRemote {
		remote := strings.TrimPrefix(r.ref, "refs/remotes/")
		for _, b := range m.data.branches {
			if !b.IsRemote && b.Upstream == remote && b.FullRef == "refs/heads/"+local {
				ref = b.FullRef
				break
			}
		}
	}
	hid := m.activeHostID()
	target, repoPath, ctx, svc := m.active.target(), m.active.repoPath(), m.ctx, m.servicesForHost(hid)
	if svc == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	branches, currentBranch := m.data.branches, m.data.branch
	d := &dialog{kind: "checkout-wait", hostID: hid, title: "Checkout Branch", description: r.name, loading: true}
	m.dialog = d
	return func() tea.Msg {
		msg := checkoutMsg{origin: d, ref: ref, name: r.name, target: target, branch: targetBranch}
		if err := requireCheckout(ctx, svc.Workspace, target); err != nil {
			msg.err = err
			return msg
		}
		trees, err := svc.Worktree.List(ctx, repoPath)
		if err != nil {
			msg.err = err
			return msg
		}
		plan := groveapp.PlanBranchCheckout(branches, trees, target, currentBranch, false, targetBranch)
		if plan.Kind == groveapp.CheckoutAlreadyCurrent {
			msg.plan = plan
			return msg
		}
		if plan.Kind == groveapp.CheckoutHeldByWorktree {
			msg.plan = plan
			if i := slices.IndexFunc(trees, func(t model.WorktreeInfo) bool { return t.Path == plan.WorktreePath }); i >= 0 {
				msg.tree = trees[i]
			}
			return msg
		}
		files, err := svc.Diff.ListChanges(ctx, target)
		msg.dirty, msg.err = len(files), err
		if err == nil {
			msg.plan = groveapp.PlanBranchCheckout(branches, trees, target, currentBranch, len(files) > 0, targetBranch)
		}
		return msg
	}
}

func (m *app) applyCheckout(msg checkoutMsg) tea.Cmd {
	if m.dialog != msg.origin {
		return nil
	}
	d := m.dialog
	d.loading, d.err = false, msg.err
	if msg.err != nil {
		return nil
	}
	svc, target := m.servicesForHost(d.hostID), msg.target
	if svc == nil {
		d.err = errors.New("host is offline")
		return nil
	}
	if msg.plan.Kind == groveapp.CheckoutAlreadyCurrent {
		m.dialog = nil
		return nil
	}
	if msg.plan.Kind == groveapp.CheckoutHeldByWorktree && msg.tree.Path != "" {
		d.kind, d.title, d.warning = "confirm", "Jump to Worktree", true
		d.description = fmt.Sprintf("Branch %q is checked out in %s", msg.name, msg.tree.Path)
		d.submit = func(*dialog) tea.Cmd {
			tree := msg.tree
			row := m.active
			row.tree = &tree
			m.dialog = nil
			return m.activate(row, true)
		}
		return nil
	}
	runCheckout := func(ctx context.Context, saveStash, reapplyStash bool) (string, error) {
		outcome, err := groveapp.ExecuteCheckout(ctx, svc.Branch, svc.Stash, svc.Worktree, groveapp.CheckoutRequest{
			TargetPath:   target,
			Target:       msg.branch,
			BaseRef:      msg.ref,
			SaveStash:    saveStash,
			ReapplyStash: reapplyStash,
		})
		if err != nil {
			return "", err
		}
		switch outcome.Kind {
		case groveapp.CheckoutOutcomeHeldByWorktree:
			return "", fmt.Errorf("branch %q is checked out in %s", outcome.Label, outcome.WorktreePath)
		case groveapp.CheckoutOutcomeNeedsStash:
			return "", branch.ErrDirtyWorkingTree
		default:
			switch {
			case outcome.HasConflicts:
				return "Switched to " + outcome.Label + " · stash reapply conflicts (stash preserved)", nil
			case outcome.ReapplyError != "":
				return outcome.ReapplyError, nil
			case outcome.Reapplied:
				return "Switched to " + outcome.Label + " · reapplied changes", nil
			case outcome.SaveStash:
				return "Stashed changes · switched to " + outcome.Label, nil
			default:
				return "Switched to " + outcome.Label, nil
			}
		}
	}
	if msg.plan.Kind == groveapp.CheckoutReady {
		m.dialog = nil
		return m.repoAction("Checking out branch…", nil, func(ctx context.Context) (string, error) {
			return runCheckout(ctx, false, false)
		})
	}
	reapplyDefault := m.cfg == nil || m.cfg.UI.StashSwitchReapply
	d.kind, d.title, d.warning = "confirm", "Stash & Switch", true
	d.description = fmt.Sprintf("%d local changes on %q. Stash and switch to %q?", msg.dirty, m.data.branch, msg.name)
	d.toggles = []dialogToggle{
		{"Include untracked (-u)", "u", true},
		{"Reapply changes after switching", "a", reapplyDefault},
	}
	d.submit = func(d *dialog) tea.Cmd {
		include, reapply := d.checked(0), d.checked(1)
		return tea.Batch(m.rememberStashSwitchReapply(reapply), m.repoAction("Stashing and switching…", d, func(ctx context.Context) (string, error) {
			if include {
				return runCheckout(ctx, true, reapply)
			}
			changes, err := svc.Diff.ListChanges(ctx, target)
			if err != nil {
				return "", err
			}
			var beforeStash groveapp.StashSnapshot
			if reapply {
				beforeStash, err = groveapp.SnapshotTopStash(ctx, svc.Stash, target)
				if err != nil {
					return "", err
				}
			}
			if slices.ContainsFunc(changes, func(f model.FileChange) bool { return f.Status != "?" }) {
				if _, err := svc.Stash.Save(ctx, target, stash.SaveOptions{Message: "grove: before switching to " + msg.ref}); err != nil {
					return "", err
				}
				changes, err = svc.Diff.ListChanges(ctx, target)
				if err != nil || slices.ContainsFunc(changes, func(f model.FileChange) bool { return f.Status != "?" }) {
					return "", errors.Join(err, errors.New("Tracked changes remain after saving the stash"))
				}
			}
			res, err := svc.Branch.Switch(ctx, target, msg.ref)
			if err != nil {
				return "", err
			}
			label := defaultText(msg.name, res.Target)
			if reapply {
				re := groveapp.ReapplyCreatedStash(ctx, svc.Branch, svc.Stash, target, label, beforeStash)
				switch {
				case re.HasConflicts:
					return "Switched to " + label + " · stash reapply conflicts (stash preserved)", nil
				case re.Error != "":
					return re.Error, nil
				case re.Reapplied:
					return "Switched to " + label + " · reapplied changes", nil
				}
			}
			return defaultText(res.Output, res.Operation+" "+res.Target), nil
		}))
	}
	return nil
}

func (m *app) refAction(k string, r refRow) tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	svc, target := activeSvc.Branch, m.active.target()
	branchRow, tagRow := r.kind == "branch", r.kind == "tag"
	switch k {
	case "n":
		return m.newBranch(r.ref, r.nameIfRef())
	case "T":
		return m.newTag(r.ref, r.nameIfRef())
	case "M", "r", "f":
		if !branchRow || r.branch.IsCurrent {
			if k == "f" {
				return m.batch([]string{m.active.repoPath()}, false)
			}
			return nil
		}
		if k == "f" {
			return m.branchAction("Fast-forwarding…", nil, func(ctx context.Context) (model.BranchOpResult, error) { return svc.FastForward(ctx, target, r.ref) })
		}
		if k == "M" {
			m.openConfirm("Merge Branch", "Merge "+r.name+" into "+m.data.branch+"?", false, "--no-ff", func(ctx context.Context, noFF bool) (string, error) {
				result, err := svc.Merge(ctx, target, r.ref, noFF)
				return result.Output, err
			})
			return m.startDialogConflictCheck(m.dialog, model.ConflictCheckMerge, func(ctx context.Context) (model.ConflictCheckResult, error) {
				return svc.CheckConflicts(ctx, target, model.ConflictCheckRequest{
					Kind:      model.ConflictCheckMerge,
					SourceRef: r.ref,
					TargetRef: "HEAD",
				})
			})
		} else {
			m.openConfirm("Rebase Branch", "Rebase "+m.data.branch+" onto "+r.name+"?", false, "", func(ctx context.Context, _ bool) (string, error) {
				result, err := svc.Rebase(ctx, target, r.ref)
				return result.Output, err
			})
			return m.startDialogConflictCheck(m.dialog, model.ConflictCheckRebase, func(ctx context.Context) (model.ConflictCheckResult, error) {
				return svc.CheckConflicts(ctx, target, model.ConflictCheckRequest{
					Kind:      model.ConflictCheckRebase,
					SourceRef: "HEAD",
					TargetRef: r.ref,
				})
			})
		}
	case "R":
		if !branchRow || r.branch.IsRemote {
			return nil
		}
		d := &dialog{kind: "form", title: "Rename Branch", context: "Old: " + r.name, fields: []inputField{{label: "New branch"}}}
		d.submit = func(d *dialog) tea.Cmd {
			if !d.require(0) {
				return nil
			}
			name := d.value(0)
			return m.branchAction("Renaming branch…", d, func(ctx context.Context) (model.BranchOpResult, error) {
				return svc.RenameBranch(ctx, target, r.ref, name)
			})
		}
		m.dialog = d
	case "d":
		switch {
		case branchRow && !r.branch.IsRemote:
			branches := m.data.branches
			remoteRef := branch.MatchingRemoteBranch(r.branch, branches, "origin")
			d := &dialog{kind: "delete-branch", title: "Delete Branch", description: "Delete local branch " + r.name + "?", destructive: true}
			if remoteRef != "" {
				d.toggles = []dialogToggle{{"Also delete " + strings.TrimPrefix(remoteRef, "refs/remotes/"), "r", false}}
			}
			d.submit = func(d *dialog) tea.Cmd {
				force, needsForce := d.toggleChecked("F")
				if needsForce && !force {
					d.err = errors.New("Press F to explicitly enable force deletion")
					return nil
				}
				deleteRemote, _ := d.toggleChecked("r")
				return m.repoAction("Deleting branch…", d, func(ctx context.Context) (string, error) {
					res, err := groveapp.DeleteBranchWithRemote(ctx, svc, groveapp.DeleteBranchOptions{
						TargetPath:    target,
						Branch:        r.branch,
						Branches:      branches,
						DefaultRemote: "origin",
						Force:         force,
						DeleteRemote:  deleteRemote,
					})
					if err != nil {
						return "", err
					}
					if res.RemoteErr != nil {
						return "", res.RemoteErr
					}
					if res.RemoteRef != "" {
						return "Deleted " + r.name + " and " + strings.TrimPrefix(res.RemoteRef, "refs/remotes/"), nil
					}
					return "Deleted " + r.name, nil
				})
			}
			m.dialog = d
		case tagRow:
			m.openConfirm("Delete Tag", "Delete "+r.name+"?", true, "Also delete tag from origin", func(ctx context.Context, remote bool) (string, error) {
				result, err := svc.DeleteTag(ctx, target, r.name, remote)
				return result.Output, err
			})
			m.dialog.toggles[0].key = "r"
		case r.kind == "stash":
			m.dropStash(r.stash)
		}
	case "g":
		if r.kind == "stash" {
			return m.applyStash("pop", r.stash)
		}
	case "P":
		if tagRow {
			return m.branchAction("Pushing tag…", nil, func(ctx context.Context) (model.BranchOpResult, error) { return svc.PushTag(ctx, target, r.name) })
		}
		if branchRow && !r.branch.IsRemote {
			return m.openPush(r.branch.FullRef)
		}
	case "U":
		if tagRow || r.key == "Tags" {
			return m.branchAction("Pushing all tags…", nil, func(ctx context.Context) (model.BranchOpResult, error) { return svc.PushAllTags(ctx, target) })
		}
	}
	return nil
}

func (r refRow) nameIfRef() string {
	if r.ref == "" {
		return ""
	}
	return r.name
}

func (m *app) applyStash(op string, item model.StashItem) tea.Cmd {
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	svc, path := activeSvc.Stash, m.active.target()
	if m.guardOperation() {
		return nil
	}
	return m.repoAction("Updating stash…", nil, func(ctx context.Context) (string, error) {
		list, err := svc.List(ctx, path)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(list, func(s model.StashItem) bool { return s.Ref == item.Ref && s.Hash == item.Hash }) {
			return "", errors.New("The stash list changed. Refresh and select the stash again")
		}
		if op == "apply" {
			err = svc.Apply(ctx, path, item.Ref)
		} else {
			err = svc.Pop(ctx, path, item.Ref)
		}
		if err != nil {
			return "", err
		}
		if op == "pop" {
			return "Applied and deleted stash", nil
		}
		return "Stash " + op + " complete", nil
	})
}

func (m *app) dropStash(item model.StashItem) {
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return
	}
	svc, path := activeSvc.Stash, m.active.target()
	m.openConfirm("Drop Stash", "Permanently drop "+item.Ref+" · "+item.Message+"?", true, "", func(ctx context.Context, _ bool) (string, error) {
		list, err := svc.List(ctx, path)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(list, func(s model.StashItem) bool { return s.Ref == item.Ref && s.Hash == item.Hash }) {
			return "", errors.New("The stash list changed. Refresh and select the stash again")
		}
		return "Dropped " + item.Ref, svc.Drop(ctx, path, item.Ref)
	})
}

func (m *app) openFlow() tea.Cmd {
	if m.guardOperation() {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	d := &dialog{kind: "flow", hostID: m.activeHostID(), flow: m.data.flow}
	d.flowKind, d.flowName, _ = activeSvc.GitFlow.MatchBranch(d.flow, m.data.branch)
	m.dialog = d
	if !d.flow.Initialized {
		m.flowConfig(d)
	}
	return nil
}

func (m *app) flowConfig(parent *dialog) {
	cfg := parent.flow
	if cfg.ProductionBranch == "" {
		cfg.ProductionBranch = "main"
	}
	if cfg.DevelopBranch == "" {
		cfg.DevelopBranch = "develop"
	}
	if cfg.FeaturePrefix == "" {
		cfg.FeaturePrefix = "feature/"
	}
	if cfg.ReleasePrefix == "" {
		cfg.ReleasePrefix = "release/"
	}
	if cfg.HotfixPrefix == "" {
		cfg.HotfixPrefix = "hotfix/"
	}
	d := &dialog{kind: "fields", title: "Configure Git Flow", fields: []inputField{
		{label: "Production branch", value: cfg.ProductionBranch}, {label: "Develop branch", value: cfg.DevelopBranch},
		{label: "Feature prefix", value: cfg.FeaturePrefix}, {label: "Release prefix", value: cfg.ReleasePrefix},
		{label: "Hotfix prefix", value: cfg.HotfixPrefix}, {label: "Tag prefix", value: cfg.TagPrefix},
	}}
	if parent.flow.Initialized {
		d.parent = parent
	}
	d.hostID = parent.hostID
	activeSvc := m.servicesForHost(parent.hostID)
	if activeSvc == nil {
		return
	}
	svc, target := activeSvc.GitFlow, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		for i := range 5 {
			if !d.require(i) {
				return nil
			}
		}
		if err := groveapp.ValidateGitFlowInit(d.value(0), d.value(1)); err != nil {
			d.err = err
			return nil
		}
		cfg := model.GitFlowConfig{ProductionBranch: d.value(0), DevelopBranch: d.value(1), FeaturePrefix: d.value(2),
			ReleasePrefix: d.value(3), HotfixPrefix: d.value(4), TagPrefix: d.value(5)}
		return m.repoAction("Configuring Git Flow…", d, func(ctx context.Context) (string, error) { return "Git Flow configured", svc.Init(ctx, target, cfg) })
	}
	m.dialog = d
}

func (d *dialog) flowOptions() []string {
	options := []string{"Start Feature…", "Start Release…", "Start Hotfix…", "Reconfigure Git Flow…"}
	if d.flowName != "" {
		options = append([]string{fmt.Sprintf("Finish %s %q…", d.flowKind, d.flowName)}, options...)
	}
	return options
}

func (m *app) flowSelect(parent *dialog) tea.Cmd {
	i := parent.index
	if parent.flowName != "" {
		if i == 0 {
			return m.finishFlow(parent)
		}
		i--
	}
	if i == 3 {
		m.flowConfig(parent)
		return nil
	}
	kinds := [3]model.GitFlowKind{model.FlowFeature, model.FlowRelease, model.FlowHotfix}
	prefixes := [3]string{parent.flow.FeaturePrefix, parent.flow.ReleasePrefix, parent.flow.HotfixPrefix}
	kind := kinds[i]
	d := &dialog{kind: "form", hostID: parent.hostID, title: strings.TrimSuffix(parent.flowOptions()[parent.index], "…"), context: prefixes[i],
		parent: parent, fields: []inputField{{label: "Name"}}}
	activeSvc := m.servicesForHost(parent.hostID)
	if activeSvc == nil {
		return nil
	}
	svc, target := activeSvc.GitFlow, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		if !d.require(0) {
			return nil
		}
		name := d.value(0)
		return m.branchAction("Starting Git Flow branch…", d, func(ctx context.Context) (model.BranchOpResult, error) { return svc.Start(ctx, target, kind, name) })
	}
	m.dialog = d
	return nil
}

func (m *app) finishFlow(parent *dialog) tea.Cmd {
	kind, name := parent.flowKind, parent.flowName
	d := &dialog{kind: "finish-flow", title: "Finish " + string(kind), description: name, parent: parent,
		toggles: []dialogToggle{{"Delete branch", "d", true}}}
	if kind != model.FlowFeature {
		d.fields = []inputField{{label: "Tag message (optional)"}}
		d.toggles = append(d.toggles, dialogToggle{"Skip tag", "t", false})
	}
	d.hostID = parent.hostID
	activeSvc := m.servicesForHost(parent.hostID)
	if activeSvc == nil {
		return nil
	}
	svc, branchSvc, target := activeSvc.GitFlow, activeSvc.Branch, m.active.target()
	d.submit = func(d *dialog) tea.Cmd {
		opts := gitflow.FinishOptions{DeleteBranch: d.checked(0), NoTag: d.checked(1)}
		if len(d.fields) > 0 {
			opts.TagMessage = d.value(0)
		}
		return m.branchAction("Finishing Git Flow branch…", d, func(ctx context.Context) (model.BranchOpResult, error) {
			return svc.Finish(ctx, target, kind, name, opts)
		})
	}
	m.dialog = d
	if branchSvc == nil || !parent.flow.Initialized || m.data.branch == "" {
		return nil
	}
	cfg, branchName := parent.flow, m.data.branch
	return m.startDialogConflictCheck(d, model.ConflictCheckMerge, func(ctx context.Context) (model.ConflictCheckResult, error) {
		return groveapp.CheckGitFlowFinishConflicts(ctx, branchSvc, target, cfg, kind, branchName)
	})
}

func (m *app) openLFS() tea.Cmd {
	d := &dialog{kind: "lfs", hostID: m.activeHostID(), target: m.active.target(), lfs: m.data.lfs}
	m.dialog = d
	return m.loadLFSDialog(d, false)
}

func (m *app) loadLFSDialog(d *dialog, locks bool) tea.Cmd {
	d.locks, d.loading, d.index, d.err = locks, true, 0, nil
	d.loadID++
	id := d.loadID
	activeSvc := m.servicesForHost(d.hostID)
	if activeSvc == nil {
		d.loading, d.err = false, errors.New("host is offline")
		return nil
	}
	ctx, ws, svc, target := gitexec.WithBackground(m.ctx), activeSvc.Workspace, activeSvc.LFS, d.target
	return func() tea.Msg {
		msg := lfsDialogMsg{origin: d, id: id, locks: locks}
		if err := requireCheckout(ctx, ws, target); err != nil {
			msg.err = err
			return msg
		}
		if locks {
			msg.items, msg.err = svc.ListLocks(ctx, target)
			return msg
		}
		msg.status, msg.err = svc.Status(ctx, target)
		if msg.err == nil && msg.status.Enabled {
			msg.files, msg.err = svc.ListTrackedFiles(ctx, target)
		}
		return msg
	}
}

func (m *app) applyLFSDialog(msg lfsDialogMsg) tea.Cmd {
	d := m.dialog
	if d != msg.origin || d.loadID != msg.id {
		return nil
	}
	d.loading, d.err = false, msg.err
	if msg.locks {
		d.lfsLocks = msg.items
	} else {
		d.lfs, d.lfsFiles = msg.status, msg.files
	}
	return nil
}

func (m *app) pullLFS(path string, d *dialog) tea.Cmd {
	hid := m.activeHostID()
	if d != nil && d.hostID != "" {
		hid = d.hostID
	}
	activeSvc := m.servicesForHost(hid)
	if activeSvc == nil {
		return nil
	}
	svc, target := activeSvc.LFS, m.active.target()
	return m.repoAction("Pulling LFS objects…", d, func(ctx context.Context) (string, error) { return svc.Pull(ctx, target, path) })
}

func (m *app) lfsKey(d *dialog, k string) tea.Cmd {
	activeSvc := m.servicesForHost(d.hostID)
	if activeSvc == nil {
		d.err = errors.New("host is offline")
		return nil
	}
	svc, target := activeSvc.LFS, d.target
	if k == "tab" && d.lfs.Installed && d.lfs.Enabled {
		return m.loadLFSDialog(d, !d.locks)
	}
	if k == "r" {
		return m.loadLFSDialog(d, d.locks)
	}
	if !d.lfs.Installed {
		return nil
	}
	if k == "i" {
		return m.repoAction("Initializing Git LFS…", d, func(ctx context.Context) (string, error) {
			return "Git LFS initialized locally", svc.Install(ctx, target)
		})
	}
	if !d.lfs.Enabled {
		return nil
	}
	if d.locks {
		if index, ok := listMove(k, d.index, len(d.lfsLocks), 6); ok {
			d.index = index
			return nil
		}
		if k == "u" && d.index < len(d.lfsLocks) {
			lock := d.lfsLocks[d.index]
			m.openConfirm("Unlock LFS File", lock.Path+" · "+lock.Owner, true, "Force unlock", func(ctx context.Context, force bool) (string, error) {
				return "Unlocked " + lock.Path, svc.Unlock(ctx, target, lock.Path, force)
			})
			m.dialog.parent = d
		}
		return nil
	}
	if index, ok := listMove(k, d.index, len(d.lfsFiles), 6); ok {
		d.index = index
		return nil
	}
	switch k {
	case "enter":
		if d.index < len(d.lfsFiles) {
			return m.pullLFS(d.lfsFiles[d.index].Path, d)
		}
	case "p":
		return m.pullLFS("", d)
	case "f":
		return m.repoAction("Fetching LFS objects…", d, func(ctx context.Context) (string, error) { return svc.Fetch(ctx, target) })
	case "x":
		m.openConfirm("Prune LFS Objects", "Remove old local LFS objects?", true, "Dry run", func(ctx context.Context, dry bool) (string, error) { return svc.Prune(ctx, target, dry) })
		m.dialog.parent = d
	case "t", "u", "l":
		title, field := "Track LFS Pattern", "Pattern"
		if k == "u" {
			title = "Untrack LFS Pattern"
		}
		if k == "l" {
			title, field = "Lock LFS File", "File path"
		}
		child := &dialog{kind: "form", title: title, parent: d, fields: []inputField{{label: field}}}
		if k == "l" && d.index < len(d.lfsFiles) {
			child.fields[0].value = d.lfsFiles[d.index].Path
		}
		child.submit = func(c *dialog) tea.Cmd {
			if !c.require(0) {
				return nil
			}
			value := c.value(0)
			return m.repoAction(title+"…", c, func(ctx context.Context) (string, error) {
				switch k {
				case "t":
					return "", svc.Track(ctx, target, value)
				case "u":
					return "", svc.Untrack(ctx, target, value)
				default:
					return "", svc.Lock(ctx, target, value)
				}
			})
		}
		m.dialog = child
	}
	return nil
}

func (m *app) worktreeKey(d *dialog, k string) tea.Cmd {
	if index, ok := listMove(k, d.index, len(d.trees), 6); ok {
		d.index = index
		return nil
	}
	activeSvc := m.servicesForHost(d.hostID)
	if activeSvc == nil {
		d.err = errors.New("host is offline")
		return nil
	}
	svc, path := activeSvc.Worktree, d.repoPath
	if k == "c" {
		child := &dialog{kind: "create-tree", hostID: d.hostID, title: "Create Worktree", parent: d, repoPath: path,
			fields: []inputField{{label: "Branch"}}, toggles: []dialogToggle{{"Create a new branch", "tab", true}}}
		child.submit = func(c *dialog) tea.Cmd {
			if !c.require(0) {
				return nil
			}
			opts := worktree.CreateOptions{Branch: c.value(0), NewBranch: c.checked(0)}
			return m.mutateHost(d.hostID, path, "Creating worktree…", c, func(ctx context.Context) ([]string, error) {
				info, err := svc.Create(ctx, path, opts)
				if err != nil {
					return nil, err
				}
				return []string{"Created worktree at " + terminalText(info.Path)}, nil
			})
		}
		m.dialog = child
		return nil
	}
	if d.index >= len(d.trees) {
		return nil
	}
	tree := d.trees[d.index]
	switch k {
	case "enter":
		hid := hostIDOrLocal(d.hostID)
		repos := m.hostReposSlice(hid)
		index := slices.IndexFunc(repos, func(r model.RepoSummary) bool { return r.Path == path })
		if index < 0 || tree.IsPrunable {
			return nil
		}
		repo := &repos[index]
		m.dialog = nil
		return m.activate(repoRow{hostID: hid, group: repo.Group, repo: repo, tree: &tree}, true)
	case "y":
		return m.copyText(tree.Path, "worktree path")
	case "D":
		if tree.IsMain {
			d.err = errors.New("Select a linked worktree to remove")
			return nil
		}
		child := &dialog{kind: "remove-tree", hostID: d.hostID, title: "Remove Worktree", description: tree.Path, parent: d, destructive: true, tree: tree,
			toggles: []dialogToggle{{"Force removal", "F", false}}}
		if tree.IsMerged && !tree.IsDetached {
			child.toggles = append(child.toggles, dialogToggle{"Delete merged branch", "b", false})
		}
		child.submit = func(c *dialog) tea.Cmd {
			if c.tree.IsDirty && !c.checked(0) {
				c.err = worktree.ErrWorktreeDirty
				return nil
			}
			opts := worktree.RemoveOptions{Force: c.checked(0), DeleteBranch: c.checked(1), DeleteOnlyIfMerged: true}
			return m.mutateHost(d.hostID, path, "Removing worktree…", c, func(ctx context.Context) ([]string, error) {
				if err := svc.SafeRemove(ctx, path, tree.Path, opts); err != nil {
					return nil, err
				}
				return []string{"Removed worktree at " + terminalText(tree.Path)}, nil
			})
		}
		m.dialog = child
	}
	return nil
}

func (m *app) closeDialog(d *dialog) tea.Cmd {
	clearDialogSecrets(d)
	m.dialog = d.parent
	if d.kind == "results" && d.parent != nil {
		if d.parent.kind == "lfs" && !d.parent.locks {
			return m.loadLFSDialog(d.parent, false)
		}
		if d.parent.kind == "worktrees" {
			hid := hostIDOrLocal(d.parent.hostID)
			repos := m.hostReposSlice(hid)
			for i := range repos {
				if repos[i].Path == d.parent.repoPath {
					return m.openWorktrees(repoRow{hostID: hid, repo: &repos[i], group: repos[i].Group})
				}
			}
		}
	}
	return nil
}

func (m *app) dialogKey(key tea.KeyMsg) tea.Cmd {
	d, k := m.dialog, key.String()
	if d.kind == "askpass" {
		return m.askPassKey(d, key)
	}
	if isSSHConsentDialog(d) {
		return m.sshConsentKey(d, key)
	}
	if k == "esc" && m.activeBusy() == "" {
		if m.cancelSettingsInput(d) {
			return nil
		}
		return m.closeDialog(d)
	}
	if d.kind == "help" && k == "?" {
		m.dialog = nil
		return nil
	}
	if m.activeBusy() != "" {
		return nil
	}
	if d.loading && !(d.kind == "lfs" && (k == "tab" || k == "r")) {
		return nil
	}
	switch d.kind {
	case "palette":
		return m.paletteKey(d, key)
	case "table-format", "table-key", "table-cell":
		return m.tableDialogKey(d, k)
	case "open-in":
		return m.openInKey(d, k)
	case "host-scope":
		return m.hostScopeKey(d, k)
	case "settings-app":
		if k == "enter" {
			return d.submit(d)
		}
		d.index, _ = listMove(k, d.index, len(d.paths), 8)
	case "settings", "onboarding":
		return m.settingsKey(d, key)
	case "error-details", "batch-report":
		return m.feedbackKey(d, k)
	case "update-details":
		return m.updateDialogKey(d, k)
	case "commit":
		return m.commitKey(d, key)
	case "worktrees":
		return m.worktreeKey(d, k)
	case "lfs":
		return m.lfsKey(d, k)
	case "flow":
		if k == "enter" {
			return m.flowSelect(d)
		}
		d.index, _ = listMove(k, d.index, len(d.flowOptions()), 6)
	case "batch":
		if k == "enter" {
			m.dialog = nil
			if len(d.batchTargets) > 0 {
				return m.batchTargets(d.batchTargets, d.index == 1)
			}
			return m.batchForHost(d.hostID, d.paths, d.index == 1)
		}
		d.index, _ = listMove(k, d.index, 2, 2)
	case "push":
		return m.pushDialogKey(d, k)
	case "pull":
		if k == "enter" {
			if m.guardOperation() {
				return nil
			}
			activeSvc := m.servicesForHost(d.hostID)
			if activeSvc == nil {
				d.err = errors.New("host is offline")
				return nil
			}
			svc, path, strategy := activeSvc.Branch, m.active.target(), d.index
			return m.branchAction("Updating branch…", d, func(ctx context.Context) (model.BranchOpResult, error) {
				if strategy == 3 {
					return svc.FastForward(ctx, path, "@{upstream}")
				}
				return svc.Pull(ctx, path, []model.PullStrategy{model.PullFFOnly, model.PullRebase, model.PullMerge}[strategy])
			})
		}
		d.index, _ = listMove(k, d.index, 4, 4)
	case "checkout-commit":
		switch k {
		case "n":
			if d.newFrom != nil {
				return d.newFrom()
			}
		case "enter":
			if d.index < len(d.branches) {
				b := d.branches[d.index]
				return m.checkoutBranch(refRow{kind: "branch", ref: b.FullRef, name: b.Name, branch: b})
			}
			activeSvc := m.activeServices()
			if activeSvc == nil {
				d.err = errors.New("host is offline")
				return nil
			}
			svc, target, ref := activeSvc.Branch, m.active.target(), d.ref
			return m.repoAction("Checkout Commit…", d, func(ctx context.Context) (string, error) {
				r, err := svc.CheckoutCommit(ctx, target, ref)
				return r.Output, err
			})
		default:
			d.index, _ = listMove(k, d.index, len(d.branches)+1, 6)
		}
	case "reset":
		if k == "enter" {
			activeSvc := m.activeServices()
			if activeSvc == nil {
				d.err = errors.New("host is offline")
				return nil
			}
			svc, path, ref, mode := activeSvc.Branch, m.active.target(), d.ref, []model.ResetMode{model.ResetSoft, model.ResetMixed, model.ResetHard}[d.index]
			return m.branchAction("Resetting branch…", d, func(ctx context.Context) (model.BranchOpResult, error) { return svc.Reset(ctx, path, ref, mode) })
		}
		d.index, _ = listMove(k, d.index, 3, 3)
	case "health":
		choices := d.maintenanceChoices()
		switch k {
		case " ":
			value := choices[d.index].value
			*value = !*value
			d.err = nil
		case "enter":
			if d.report.Status != model.HealthError {
				return m.maintain(d)
			}
		default:
			d.index, _ = listMove(k, d.index, len(choices), 6)
		}
	case "results":
		if k == "enter" {
			return m.closeDialog(d)
		}
		d.index, _ = listMove(k, d.index, len(d.results), 8)
	case "help":
		count := len(helpRows(max(1, helpWidth(m.width)-6)))
		d.index, _ = listMove(k, d.index, count, 8)
	case "remote-host":
		return m.remoteHostKey(d, key)
	case "form", "fields", "tag", "create-tree", "finish-flow", "confirm", "delete-branch", "remove-tree":
		return m.formKey(d, key)
	}
	return nil
}

func (m *app) formKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	k := key.String()
	if k == "enter" && d.submit != nil {
		return d.submit(d)
	}
	if k == "n" && d.newFrom != nil {
		return d.newFrom()
	}
	if len(d.fields) > 1 || d.kind == "tag" || d.kind == "finish-flow" && len(d.fields) > 0 {
		count := len(d.fields) + len(d.toggles)
		switch k {
		case "tab":
			d.field = (d.field + 1) % count
			return nil
		case "shift+tab":
			d.field = (d.field + count - 1) % count
			return nil
		case " ":
			if d.field >= len(d.fields) {
				t := &d.toggles[d.field-len(d.fields)]
				t.checked = !t.checked
				return nil
			}
		}
	} else {
		for i := range d.toggles {
			t := &d.toggles[i]
			if k == t.key && (!key.Paste || k == "tab") {
				t.checked = !t.checked
				d.err = nil

				return nil
			}
		}
	}
	if d.field < len(d.fields) {
		d.fields[d.field].value = editInput(d.fields[d.field].value, key)
		d.err = nil
	}
	return nil
}

type amendSubjectMsg struct {
	origin        *dialog
	subject, body string
	err           error
}

func (m *app) commitKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	k := key.String()
	switch {
	case k == "ctrl+p":
		staged, _, _ := stagedTally(m.data.changes)
		return m.submitCommit(d, staged, true)
	case k == "ctrl+s" || k == "ctrl+d" || k == "enter" && d.field != 1:
		return d.submit(d)
	case k == "tab":
		d.field = (d.field + 1) % 3
	case k == "shift+tab":
		d.field = (d.field + 2) % 3
	case k == "ctrl+a" || k == " " && d.field == 2 && !key.Paste:
		d.toggles[0].checked = !d.checked(0)
		d.err = nil
		if d.checked(0) && d.value(0) == "" && d.value(1) == "" {
			activeSvc := m.servicesForHost(d.hostID)
			if activeSvc == nil {
				return nil
			}
			ctx, svc, path := gitexec.WithBackground(m.ctx), activeSvc.History, d.target
			return func() tea.Msg {
				c, err := svc.GetCommitDetail(ctx, path, "HEAD")
				return amendSubjectMsg{d, c.Subject, c.Body, err}
			}
		}
	case d.field == 1 && k == "enter":
		d.fields[1].value += "\n"
	case d.field == 1 && key.Type == tea.KeyRunes && key.Paste:
		for i, line := range strings.Split(strings.ReplaceAll(string(key.Runes), "\r\n", "\n"), "\n") {
			if i > 0 {
				d.fields[1].value += "\n"
			}
			d.fields[1].value = editInput(d.fields[1].value, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(line)})
		}
	case d.field < 2:
		d.fields[d.field].value = editInput(d.fields[d.field].value, key)
		d.err = nil
	}
	return nil
}

func (m *app) commitContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	count := utf8.RuneCountInString(d.fields[0].value)
	counter := fmt.Sprintf("%d/50", count)
	counterStyle := s.Muted
	switch {
	case count > 72:
		counter += " ✕"
		counterStyle = s.HealthErr.Bold(true)
	case count > 50:
		counter += " ▲"
		counterStyle = s.HealthWarn.Bold(true)
	}
	input := lipgloss.NewStyle().Foreground(tuiTextPrimary).Background(tuiBgInput)
	subject := terminalText(d.fields[0].value)
	if d.field == 0 {
		subject = ansi.TruncateLeft(subject, max(0, lipgloss.Width(subject)-w+1), "") + "█"
	}
	var description []string
	for _, line := range strings.Split(d.fields[1].value, "\n") {
		description = append(description, strings.Split(ansi.Hardwrap(terminalText(line), max(1, w), true), "\n")...)
	}
	if d.field == 1 {
		last := len(description) - 1
		if lipgloss.Width(description[last]) == w {
			description = append(description, "█")
		} else {
			description[last] += "█"
		}
	}
	start := max(0, len(description)-3)
	if d.field != 1 {
		start = 0
	}
	lines := []string{
		s.Muted.Render("Target  ") + terminalText(d.target),
		alignBar(s.RepoName.Render("Subject"), counterStyle.Render(counter), w),
		input.Render(fit(subject, w)),
		s.RepoName.Render("Description (optional)"),
	}
	for _, row := range fillLines(description[start:], w, 3) {
		lines = append(lines, input.Render(row))
	}
	toggle := checkLabel(s, d.checked(0), d.toggles[0].label)
	if d.field == 2 {
		toggle = s.SelectionBar.Render("▸ ") + toggle
	}
	lines = append(lines, toggle)
	return d.title, d.context, lines, []int{2, 6, 7}[d.field], "Enter/^S commit · ^P commit & push · Tab next · Esc cancel"
}

func shortSHA(s string) string { return s[:min(7, len(s))] }

func helpWidth(w int) int { return min(84, w-4) }

type modalLayout struct {
	rect
	title, context, hint string
	start                int
	lines                []string
}

func (m *app) dialogLayout(w, h int) modalLayout {
	d := m.dialog
	width, maxHeight := 56, h-4
	switch d.kind {
	case "health", "lfs", "worktrees":
		width = 72
	case "error-details", "batch-report", "update-details":
		width = 74
	case "help":
		width = helpWidth(w)
	case "commit", "remote-host", "push":
		width = 64
	case "flow", "fields", "finish-flow":
		width = 60
	case "askpass", string(sshConsentUpload), string(sshConsentStart), string(sshConsentUpgrade):
		width = 62
	case "open-in":
		width = 52
	case "host-scope":
		width, maxHeight = 60, min(18, maxHeight)
	case "palette":
		width, maxHeight = 68, min(18, maxHeight)
	case "settings":
		width, maxHeight = settingsWidth(w), min(24, maxHeight)
	}
	width = max(1, min(width, w-4))
	contentW := max(1, width-6)
	title, context, lines, active, hint := m.dialogContent(d, contentW)
	if d.err != nil {
		diag := groveapp.DiagnoseGitError(d.err).ForCurrentBranch(m.data.branch)
		lines = append(lines, m.styles.HealthErr.Render("✕ "+terminalText(diag.Summary)))
		if diag.Hint != "" && !strings.Contains(diag.Summary, diag.Hint) {
			lines = append(lines, m.styles.HealthWarn.Render("  "+terminalText(diag.Hint)))
		}
		active = len(lines) - 1
	}
	if busy := m.activeBusy(); busy != "" && d.kind != "askpass" && !isSSHConsentDialog(d) {
		hint = busy
	}
	chrome := 3
	if maxHeight >= 5 {
		chrome = 4
	}
	capacity := max(0, maxHeight-chrome)
	start := visibleStart(max(0, active), len(lines), capacity)
	if d.kind == "help" || d.kind == "results" || d.kind == "error-details" || d.kind == "table-cell" || d.kind == "update-details" {
		start = min(d.index, max(0, len(lines)-capacity))
	}
	lines = lines[start:min(len(lines), start+capacity)]
	height := min(h, len(lines)+chrome)
	return modalLayout{rect{(w - width) / 2, (h - height) / 2, width, height}, title, context, hint, start, lines}
}

func (m *app) dialogView(w, h int) string {
	d, s := m.dialog, m.styles
	layout := m.dialogLayout(w, h)
	if layout.w < 8 || layout.h < 3 {
		return fit("Dialog", layout.w)
	}
	contentW := layout.w - 6
	padded := make([]string, 0, len(layout.lines)+2)
	for _, line := range layout.lines {
		padded = append(padded, "  "+fit(line, contentW)+"  ")
	}
	if layout.h >= len(layout.lines)+4 {
		padded = append(padded, "  "+s.ModalRule.Render(strings.Repeat("─", contentW))+"  ")
	}
	hintLine := renderModalHint(s, wholeHints(layout.hint, contentW))
	if m.activeBusy() != "" {
		hintLine = s.KeyHintDesc.Render(wholeHints(layout.hint, contentW))
	}
	padded = append(padded, "  "+hintLine)
	color := tuiAccent
	if d.destructive || d.kind == "reset" && d.index == 2 {
		color = tuiRemoved
	} else if d.warning {
		color = tuiHealthWarn
	}
	return renderFrame(paneTitleStyle(true).Render(terminalText(layout.title)),
		lipgloss.NewStyle().Foreground(color).Render(terminalText(layout.context)), "", padded, layout.w, layout.h, color, tuiBgElevated)
}

func renderModalHint(s Styles, hints string) string {
	if hints == "" {
		return ""
	}
	parts := strings.Split(hints, " · ")
	styled := make([]string, len(parts))
	keySt := lipgloss.NewStyle().Foreground(tuiTextPrimary).Bold(true)
	for i, part := range parts {
		if k, desc, ok := strings.Cut(part, " "); ok && !strings.HasPrefix(part, "~") && !strings.HasPrefix(part, "/") {
			styled[i] = keySt.Render(k) + " " + s.KeyHintDesc.Render(desc)
		} else {
			styled[i] = s.KeyHintDesc.Render(part)
		}
	}
	return strings.Join(styled, s.KeyHintSep.Render(" · "))
}

func wholeHints(hints string, w int) string {
	parts := strings.Split(hints, " · ")
	result := ""
	for i, part := range parts {
		next := part
		if result != "" {
			next = result + " · " + part
		}
		if i < len(parts)-1 && lipgloss.Width(next+" · "+parts[len(parts)-1]) > w {
			continue
		}
		if lipgloss.Width(next) <= w {
			result = next
		}
	}
	return result
}

func (m *app) dialogContent(d *dialog, w int) (title, context string, lines []string, active int, hint string) {
	s := m.styles
	if d.loading {
		return defaultText(d.title, map[string]string{"health": "Health", "worktrees": "Worktrees", "lfs": "Git LFS"}[d.kind]), "", []string{s.Muted.Render("Loading…")}, 0, "Esc close"
	}
	switch d.kind {
	case "commit":
		return m.commitContent(d, w)
	case "push":
		return m.pushDialogContent(d, w)
	case "remote-host":
		return m.remoteHostContent(d, w)
	case "askpass":
		return m.askPassContent(d, w)
	case string(sshConsentUpload), string(sshConsentStart), string(sshConsentUpgrade):
		return m.sshConsentContent(d, w)
	case "palette":
		return m.paletteContent(d, w)
	case "table-format", "table-key", "table-cell":
		return m.tableDialogContent(d, w)
	case "open-in":
		return m.openInContent(d, w)
	case "host-scope":
		return m.hostScopeContent(d, w)
	case "settings-app":
		return d.title, "", stringChoices(d.paths, d.index, w, s), d.index, "Enter select · Esc back"
	case "settings", "onboarding":
		return m.settingsContent(d, w)
	case "error-details", "batch-report":
		return m.feedbackContent(d, w)
	case "update-details":
		return m.updateDialogContent(d, w)
	case "worktrees":
		return "Worktree Manager", remotepath.Base(d.repoPath), choiceRows(d.trees, d.index, w, s, func(rs Styles, tree model.WorktreeInfo) string {
			return rs.treeStatus(tree) + rs.RowSpace.Render("  ") + rs.Muted.Render(terminalText(tree.Path))
		}), d.index, "j/k select · Enter jump · c create · y copy · D remove · Esc close"
	case "health":
		title, context = "Health Maintenance", remotepath.Base(d.repoPath)
		r := d.report
		lines = []string{s.renderHealthLabel(r.Status) + " · .git/objects " + FormatBytes(r.GitObjectsBytes) + " · .git/lfs " + FormatBytes(r.LFSBytes),
			fmt.Sprintf("%d prunable worktrees · %d cleanable refs", r.PrunableWorktrees, len(r.CleanableRefs)),
			"Missing perf config: " + s.HealthWarn.Render(terminalText(defaultText(strings.Join(r.MissingPerfConfig, ", "), "–"))),
		}
		if r.Status == model.HealthError {
			return title, context, lines, 0, "Esc close"
		}
		choices := d.maintenanceChoices()
		lines = append(lines, choiceRows(choices, d.index, w, s, func(rs Styles, c maintenanceChoice) string { return checkLabel(rs, *c.value, c.label) })...)
		lines = append(lines, s.Muted.Render("Protected: refs/heads/*, refs/remotes/*, refs/tags/*,"),
			s.Muted.Render("refs/stash, refs/orca/*, refs/archive/* are protected."))
		return title, context, lines, 3 + d.index, "j/k select · Space toggle · Enter run · Esc close"
	case "help":
		return "Keyboard Shortcuts", "", helpRows(w), d.index, "j/k scroll · ? / Esc close"
	case "results":
		res := make([]string, len(d.results))
		for i, line := range d.results {
			if i == 0 && d.err == nil && line != "" {
				res[i] = s.HealthOK.Render("✓ ") + s.RepoRow.Render(terminalText(line))
			} else {
				res[i] = s.RepoRow.Render(terminalText(line))
			}
		}
		return defaultText(d.title, "Result"), "", res, d.index, "Enter / Esc close"
	case "batch":
		options := []string{"Fetch All (--prune)", "Pull All (--ff-only)"}
		ctxLabel := fmt.Sprintf("%d repositories", len(d.paths))
		if m.hasRemoteHosts() {
			if d.hostID != "" {
				ctxLabel = m.hostDisplayName(d.hostID) + " · " + ctxLabel
			} else {
				ctxLabel = "All Hosts · " + ctxLabel
			}
		}
		return "Batch Actions", ctxLabel, stringChoices(options, d.index, w, s), d.index, "j/k select · Enter run · Esc close"
	case "pull":
		options := []string{"Pull (Fast-Forward Only)     Safe default (--ff-only)", "Pull (Rebase)                Replay local commits",
			"Pull (Merge)                 Standard merge pull", "Fast-Forward to Upstream    Local FF without fetch"}
		behind := 0
		for _, b := range m.data.branches {
			if b.IsCurrent {
				behind = b.Behind
				break
			}
		}
		return "Pull Strategy", fmt.Sprintf("%s · ↓%d behind", m.data.branch, behind), stringChoices(options, d.index, w, s), d.index, "j/k select · Enter pull · Esc close"
	case "checkout-commit":
		lines = []string{terminalText(d.description)}
		options := make([]string, 0, len(d.branches)+1)
		for _, b := range d.branches {
			if b.IsRemote {
				options = append(options, fmt.Sprintf("%s  (track '%s')", b.Name, groveapp.CheckoutLocalName(b)))
			} else {
				options = append(options, b.Name+"  (branch)")
			}
		}
		options = append(options, "Detached HEAD  ("+shortSHA(d.ref)+")")
		lines = append(lines, stringChoices(options, d.index, w, s)...)
		return d.title, d.context, lines, 1 + d.index, "j/k select · Enter checkout · n new branch · Esc cancel"
	case "reset":
		lines = []string{terminalText(d.description)}
		lines = append(lines, stringChoices([]string{"Soft   Keep index and working tree", "Mixed  Reset index, keep working tree", "Hard   Reset index and working tree"}, d.index, w, s)...)
		if d.index == 2 {
			lines = append(lines, s.HealthErr.Render("▲ Permanently discards uncommitted changes!"))
		}
		return "Reset Branch", "", lines, 1 + d.index, "j/k select · Enter reset · Esc cancel"
	case "flow":
		lines = []string{"Prod: " + terminalText(d.flow.ProductionBranch) + " · Dev: " + terminalText(d.flow.DevelopBranch)}
		if d.flowName != "" {
			lines[0] += " · Active: " + terminalText(m.data.branch)
		}
		lines = append(lines, stringChoices(d.flowOptions(), d.index, w, s)...)
		return "Git Flow", "", lines, 1 + d.index, "j/k select · Enter open · Esc close"
	case "lfs":
		return m.lfsContent(d, w)
	default:
		title, context, active, hint = d.title, d.context, 0, "Enter confirm · Esc cancel"
		if d.description != "" {
			lines = append(lines, wrapText(terminalText(d.description), w)...)
		}
		if d.kind == "tag" {
			label := "Lightweight"
			if d.value(1) != "" {
				label = "Annotated (-a)"
			}
			lines = append(lines, s.FilterBadge.Render(label))
			hint = "Tab next field · Space toggle · Enter create · Esc cancel"
		}
		if d.kind == "fields" {
			hint = "Tab next field · Enter save · Esc cancel"
		}
		if d.kind == "create-tree" {
			template := defaultText(m.cfg.WorktreeTemplate, "{repo}-{branch}")
			preview := strings.NewReplacer("{repo}", remotepath.Base(d.repoPath), "{branch}", strings.ReplaceAll(d.value(0), "/", "-")).Replace(template)
			if !isRemoteAbsPath(preview) {
				preview = remotepath.Join(m.hostPathSep(d.hostID), remotepath.Dir(d.repoPath), preview)
			}
			lines = append(lines, s.Muted.Render("Path  "+terminalText(preview)))
			hint = "Enter create · Tab switch mode · Esc back"
		}
		if d.kind == "remove-tree" {
			lines = append(lines, s.treeStatus(d.tree))
			if d.tree.IsDirty {
				lines = append(lines, s.HealthWarn.Render("▲ Force removal discards uncommitted changes."))
			}
		}
		if d.newFrom != nil {
			hint = "Enter checkout detached · n new branch here · Esc cancel"
		}
		inputBg := lipgloss.NewStyle().Foreground(tuiTextPrimary).Background(tuiBgInput)
		cursorSt := lipgloss.NewStyle().Foreground(tuiAccent).Background(tuiBgInput).Bold(true)
		for i, f := range d.fields {
			labelW := min(20, max(10, w/3))
			inputW := max(1, w-labelW-1)
			value := terminalText(f.value)
			if f.secret {
				value = strings.Repeat("•", utf8.RuneCountInString(f.value))
			}
			var display string
			if d.field == i {
				active = len(lines)
				if excess := lipgloss.Width(value) - inputW + 1; excess > 0 {
					value = ansi.TruncateLeft(value, excess, "")
				}
				pad := max(0, inputW-lipgloss.Width(value)-1)
				display = inputBg.Render(value) + cursorSt.Render("█") + inputBg.Render(strings.Repeat(" ", pad))
			} else {
				display = inputBg.Render(fit(value, inputW))
			}
			lines = append(lines, fit(s.Muted.Render(f.label), labelW)+" "+display)
		}
		for i, t := range d.toggles {
			label := t.label
			cycles := d.kind == "tag" || d.kind == "finish-flow" && len(d.fields) > 0
			if !cycles {
				label += " (" + strings.ToUpper(t.key) + ")"
			}
			rendered := checkLabel(s, t.checked, label)
			if cycles && d.field == len(d.fields)+i {
				active = len(lines)
				rendered = s.SelectionBar.Render("▸ ") + rendered
			}
			lines = append(lines, rendered)
		}
		if d.conflictKind != "" {
			strategy := model.MergeDefault
			if d.conflictKind == model.ConflictCheckMerge && d.checked(0) {
				strategy = model.MergeNoFF
			}
			summary := groveapp.SummarizeConflictCheck(d.conflictKind, strategy, d.conflictLoading, d.conflictResult)
			switch summary.Tone {
			case groveapp.ConflictToneLoading:
				lines = append(lines, s.Muted.Render("○ "+terminalText(summary.Text)))
			case groveapp.ConflictToneClean:
				lines = append(lines, s.HealthOK.Render("✓ "+terminalText(summary.Text)))
			case groveapp.ConflictToneWarn:
				lines = append(lines, s.HealthWarn.Render("▲ "+terminalText(summary.Text)))
				if files := groveapp.FormatConflictFilesInline(summary.Files, 3); files != "" {
					lines = append(lines, s.Muted.Render("  "+fit(terminalText(files), max(1, w-2))))
				}
			case groveapp.ConflictToneNeutral:
				lines = append(lines, s.Muted.Render(terminalText(summary.Text)))
			}
		}
		return
	}
}

func (m *app) lfsContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	title, context := "Git LFS · "+remotepath.Base(d.target), fmt.Sprintf("%d files · %d pointers", d.lfs.TotalFiles, d.lfs.PointerCount)
	if !d.lfs.Installed {
		return title, "", []string{s.HealthWarn.Render("▲ git-lfs not found on PATH (brew install git-lfs)")}, 0, "Esc close"
	}
	if !d.lfs.Enabled {
		return title, "", []string{"[i] Initialize Git LFS locally"}, 0, "i install · Esc close"
	}
	if d.locks {
		lines := []string{s.TabInactive.Render("Tracked & Files") + "  " + s.Brand.Render("[Locks]")}
		lines = append(lines, choiceRows(d.lfsLocks, d.index, w, s, func(rs Styles, lock model.LFSLock) string {
			return rs.RepoRow.Render(terminalText(lock.Path + " · " + lock.Owner + " · #" + lock.ID))
		})...)
		if len(d.lfsLocks) == 0 {
			lines = append(lines, s.Muted.Render("No locks."))
		}
		return title, context, lines, 1 + d.index, "u unlock · r refresh · Tab files · Esc close"
	}
	lines := []string{s.Brand.Render("[Tracked & Files]") + "  " + s.TabInactive.Render("Locks"),
		"Patterns: " + terminalText(defaultText(strings.Join(d.lfs.TrackedPatterns, "  "), "–")),
		s.Muted.Render("[t] Track · [u] Untrack · [l] Lock file · [i] Install"),
	}
	lines = append(lines, choiceRows(d.lfsFiles, d.index, w, s, func(rs Styles, f model.LFSFile) string {
		prefix := rs.HealthWarn.Render("○")
		if f.Downloaded {
			prefix = rs.HealthOK.Render("●")
		}
		return alignStyled(prefix+rs.RowSpace.Render(" ")+rs.RepoRow.Render(terminalText(f.Path)),
			rs.Muted.Render(FormatBytes(f.SizeBytes)), w-2, rs.RowSpace)
	})...)
	return title, context, lines, 3 + d.index, "Enter pull file · p pull · f fetch · x prune · Tab locks"
}

func choiceRows[T any](choices []T, selected, width int, s Styles, label func(Styles, T) string) []string {
	rows := make([]string, len(choices))
	for i, c := range choices {
		rs, mark := rowStyle(s, i == selected, true)
		rows[i] = fitStyled(mark+label(rs, c), width, rs.RowSpace)
	}
	return rows
}

func stringChoices(choices []string, selected, w int, s Styles) []string {
	return choiceRows(choices, selected, w, s, func(rs Styles, label string) string {
		return rs.RepoRow.Render(terminalText(label))
	})
}

func wrapText(text string, width int) []string {
	if width < 1 {
		return []string{text}
	}
	return strings.Split(ansi.Hardwrap(text, width, true), "\n")
}

func helpRows(width int) []string {
	type group struct {
		title string
		hints []string
	}
	groups := []group{
		{"Navigation & Panes", []string{"1/2/3 Focus pane · h/l Move", "Tab / Shift+Tab Cycle focus", "[ / ] Rail · z Zoom · \\ Stage", "/ Search · ? Help · q Quit", "Ctrl+K/: Palette · , Prefs · ! Err"}},
		{"Workspaces", []string{"j/k Move · Space/Enter Fold/Open", "* Pin · s Sort · x Hide · -/+ All", "@ Scope · g Group · 0 All", "d Dirty · W Multi-WT · w Trees", "f Fetch · B Batch · R/^R Scan"}},
		{"Branches, Tags & Flow", []string{"Space Checkout · Enter Jump", "M Merge · r Rebase · f FF", "n Branch · R Rename · d Del", "T Tag · P/U Push · g Apply&Del · y Copy", "G Flow"}},
		{"Commits & Compare", []string{"Enter Files · Space Checkout", "v/X Compare · g Reset · Esc Clear", "s Sort · i Details · y Copy SHA", "C Pick · t Revert · n Branch · T Tag"}},
		{"Local Changes & Diff", []string{"Space Stage file/hunk · {/} Hunk", "d Discard file/hunk · D Discard all", "a Toggle all · u Unstage · ` Tree/flat", "c Commit (^P push) · A Amend · s/S Stash", "h File history · V Split · Enter Load", "/ Find (n/N) · y Copy · ←/→ Pan · ^ Reset · w Ws"}},
		{"LFS & Tools", []string{"L LFS · H Health · S Save stash", "f/F Fetch · p Pull · P Push", "E lazygit · o Open In · O MR", "Conflict: C Continue · A Abort"}},
		{"Structural Diff", []string{"f Hide formatting hunks · I / # Ignore comment hunks", "w Whitespace · m Moved blocks (Enter compare)", "e / Enter Expand a gap · + / = Expand all · - Collapse all"}},
		{"Semantic Diff", []string{"t Text / Semantic · j/k Move", "/ Filter paths and values · Enter Jump to text · y Copy path"}},
		{"Tables", []string{"{/} Sheets · j/k Rows · ←/→ Pan columns · ^ Reset", "d Changed only · D Changed cols · m Headers", "f Format · K Key columns · t Table / raw", "Enter Full cell · y/Y Copy new/old"}},
		{"Images", []string{"v Side-by-side / pixel diff · o Open in viewer"}},
	}
	s := NewStyles()
	groupLines := func(g group, w int) []string {
		lines := []string{s.Brand.Render(g.title)}
		for _, hint := range g.hints {
			current := ""
			for _, shortcut := range strings.Split(hint, " · ") {
				if current == "" {
					current = shortcut
				} else if candidate := current + " · " + shortcut; lipgloss.Width(candidate) <= w {
					current = candidate
				} else {
					lines = append(lines, wrapText(current, w)...)
					current = shortcut
				}
			}
			lines = append(lines, wrapText(current, w)...)
		}
		return lines
	}
	var lines []string
	if width >= 64 {
		col := (width - 2) / 2
		for j := 0; j < len(groups); j += 2 {
			left, right := groupLines(groups[j], col), groupLines(groups[j+1], width-col-2)
			height := max(len(left), len(right))
			left, right = fillLines(left, col, height), fillLines(right, width-col-2, height)
			for i := range left {
				lines = append(lines, left[i]+"  "+right[i])
			}
			lines = append(lines, "")
		}
	} else {
		for _, g := range groups {
			lines = append(lines, groupLines(g, width)...)
			lines = append(lines, "")
		}
	}
	return lines
}

func (m *app) runDirectPush() tea.Cmd {
	svc, path := m.activeServices(), m.active.target()
	if svc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	if m.activeBusy() != "" || m.guardOperation() {
		return nil
	}
	branches := m.data.branches
	return m.repoAction("Pushing…", nil, func(ctx context.Context) (string, error) {
		return svc.Diff.Push(ctx, path, diffPushOptions(branches))
	})
}

func (m *app) openPush(preferred string) tea.Cmd {
	if m.activeServices() == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
	if m.activeBusy() != "" || m.guardOperation() {
		return nil
	}
	path := m.active.target()
	if path == "" {
		return nil
	}
	locals := groveapp.LocalPushBranches(m.data.branches)
	ps := &pushDialogState{
		branches:    locals,
		branchIdx:   -1,
		pushAllTags: m.cfg != nil && m.cfg.UI.PushAllTags,
	}
	if preferred == "" && m.data.branch != "" && !strings.HasPrefix(m.data.branch, "HEAD") {
		preferred = m.data.branch
	}
	if def, ok := groveapp.DefaultPushBranch(m.data.branches, preferred); ok {
		defName := groveapp.PushLocalBranchName(def)
		for i, b := range locals {
			if groveapp.PushLocalBranchName(b) == defName {
				ps.branchIdx = i
				break
			}
		}
	}
	ps.syncTargets(m.data.branches)
	m.dialog = &dialog{
		kind:    "push",
		title:   "Push",
		context: remotepath.Base(path),
		hostID:  m.activeHostID(),
		target:  path,
		push:    ps,
	}
	return nil
}

func (ps *pushDialogState) syncTargets(allBranches []model.BranchInfo) {
	if ps.branchIdx < 0 || ps.branchIdx >= len(ps.branches) {
		ps.targets = nil
		ps.targetIdx = 0
		return
	}
	ps.targets = groveapp.PushTargetsForBranch(ps.branches[ps.branchIdx], allBranches, "origin")
	ps.targetIdx = 0
}

func (m *app) pushDialogKey(d *dialog, k string) tea.Cmd {
	ps := d.push
	if ps == nil {
		return nil
	}
	d.err = nil
	switch k {
	case "j", "down", "tab":
		ps.row = (ps.row + 1) % 4
	case "k", "up", "shift+tab":
		ps.row = (ps.row + 3) % 4
	case "h", "left", "l", "right", " ":
		delta := 1
		if k == "h" || k == "left" {
			delta = -1
		}
		switch ps.row {
		case 0:
			if len(ps.branches) > 0 {
				if ps.branchIdx < 0 {
					ps.branchIdx = 0
				} else {
					ps.branchIdx = (ps.branchIdx + delta + len(ps.branches)) % len(ps.branches)
				}
				ps.syncTargets(m.data.branches)
			}
		case 1:
			if len(ps.targets) > 0 {
				ps.targetIdx = (ps.targetIdx + delta + len(ps.targets)) % len(ps.targets)
			}
		case 2:
			ps.pushAllTags = !ps.pushAllTags
		case 3:
			ps.forcePush = !ps.forcePush
			d.destructive = ps.forcePush
		}
	case "t":
		ps.pushAllTags = !ps.pushAllTags
	case "F":
		ps.forcePush = !ps.forcePush
		d.destructive = ps.forcePush
	case "enter":
		if m.guardOperation() {
			return nil
		}
		if ps.branchIdx < 0 || ps.branchIdx >= len(ps.branches) || ps.targetIdx < 0 || ps.targetIdx >= len(ps.targets) {
			d.err = errors.New("Select a local branch to push")
			return nil
		}
		activeSvc := m.servicesForHost(d.hostID)
		if activeSvc == nil {
			d.err = errors.New("host is offline")
			return nil
		}
		opts := groveapp.BuildPushOptions(ps.branches[ps.branchIdx], ps.targets[ps.targetIdx], ps.pushAllTags, ps.forcePush)
		path := d.target
		busyMsg := "Pushing…"
		if opts.ForceWithLease {
			busyMsg = "Force pushing…"
		}
		m.dialog = nil
		return tea.Batch(m.rememberPushAllTags(opts.PushAllTags), m.repoAction(busyMsg, nil, func(ctx context.Context) (string, error) {
			return activeSvc.Diff.Push(ctx, path, opts)
		}))
	}
	return nil
}

func (m *app) pushDialogContent(d *dialog, w int) (title, context string, lines []string, active int, hint string) {
	s := m.styles
	ps := d.push
	if ps == nil {
		return "Push", d.context, nil, 0, "Esc cancel"
	}
	ctx := d.context
	if d.hostID != "" && d.hostID != groveapp.LocalHostID {
		if host := m.hostDisplayName(d.hostID); host != "" && host != ctx {
			ctx = host + " / " + ctx
		}
	}

	var selectedBranch model.BranchInfo
	hasBranch := ps.branchIdx >= 0 && ps.branchIdx < len(ps.branches)
	if hasBranch {
		selectedBranch = ps.branches[ps.branchIdx]
	}
	var selectedTarget groveapp.PushTarget
	hasTarget := ps.targetIdx >= 0 && ps.targetIdx < len(ps.targets)
	if hasTarget {
		selectedTarget = ps.targets[ps.targetIdx]
	}

	renderRouteRow := func(label string, selected, hasChoices bool, value, meta string) string {
		rs, mark := rowStyle(s, selected, true)
		left := mark + fit(rs.Muted.Render(label), 8) + rs.RowSpace.Render(" ") + value
		right := meta
		if hasChoices {
			arrows := rs.Muted.Render("◂ ▸")
			if right != "" {
				right += rs.RowSpace.Render("  ") + arrows
			} else {
				right = arrows
			}
		}
		if right == "" {
			return fitStyled(left, w, rs.RowSpace)
		}
		rightW := lipgloss.Width(right)
		leftW := max(1, w-rightW-1)
		return fitStyled(fitStyled(left, leftW, rs.RowSpace)+rs.RowSpace.Render(" ")+right, w, rs.RowSpace)
	}

	// Row 0: Branch
	branchRS, _ := rowStyle(s, ps.row == 0, true)
	branchVal := branchRS.Muted.Render("Select a local branch…")
	branchMeta := ""
	if hasBranch {
		branchVal = branchRS.RepoRow.Render(terminalText(groveapp.PushLocalBranchName(selectedBranch)))
		branchMeta = branchRS.RenderAheadBehind(selectedBranch.Ahead, selectedBranch.Behind)
	}
	hasBranchChoices := len(ps.branches) > 1 || (!hasBranch && len(ps.branches) > 0)

	// Row 1: To
	targetRS, _ := rowStyle(s, ps.row == 1, true)
	targetVal := targetRS.Muted.Render("Select destination…")
	targetMeta := ""
	if hasTarget {
		if selectedTarget.Remote != "" && selectedTarget.RemoteBranch != "" {
			targetVal = targetRS.Muted.Render(terminalText(selectedTarget.Remote+"/")) +
				targetRS.RepoRow.Render(terminalText(selectedTarget.RemoteBranch))
		} else {
			targetVal = targetRS.RepoRow.Render(terminalText(selectedTarget.DisplayRef()))
		}
		switch {
		case selectedTarget.CreatesNew && selectedTarget.SetUpstream:
			targetMeta = targetRS.Brand.Render("new (-u)")
		case selectedTarget.CreatesNew:
			targetMeta = targetRS.Brand.Render("new")
		case selectedTarget.IsDefault:
			targetMeta = targetRS.Muted.Render("default")
		}
	}

	renderOptionRow := func(checked, selected, danger bool, label, flag, keyHint string) string {
		prefix := "  "
		if selected {
			prefix = s.SelectionBar.Render("▸ ")
		}
		box := s.Muted.Render("[ ] ")
		if checked {
			if danger {
				box = s.HealthErr.Bold(true).Render("[x] ")
			} else {
				box = s.CheckOn.Render("[x] ")
			}
		}
		left := prefix + box + s.RepoRow.Render(label)
		flagStyle := s.Muted
		if danger && checked {
			flagStyle = s.HealthErr
		}
		right := flagStyle.Render(flag) + s.Muted.Render(" ("+keyHint+")")
		rightW := lipgloss.Width(right)
		leftW := max(1, w-rightW-1)
		return fit(left, leftW) + " " + right
	}

	lines = append(lines,
		renderRouteRow("Branch", ps.row == 0, hasBranchChoices, branchVal, branchMeta),
		renderRouteRow("To", ps.row == 1, len(ps.targets) > 1, targetVal, targetMeta),
		s.ModalRule.Render(strings.Repeat("─", max(1, w))),
		renderOptionRow(ps.pushAllTags, ps.row == 2, false, "Push all tags", "--tags", "t"),
		renderOptionRow(ps.forcePush, ps.row == 3, true, "Force push", "--force-with-lease", "F"),
	)

	switch {
	case len(ps.branches) == 0:
		lines = append(lines, s.HealthWarn.Render("▲ No local branches available to push."))
	case !hasBranch:
		lines = append(lines, s.HealthWarn.Render("▲ HEAD is detached — press ←/→ on Branch to choose one."))
	case ps.forcePush:
		lines = append(lines, s.HealthErr.Render("▲ Rewrites remote history only if it matches your last fetch."))
	case selectedBranch.Behind > 0 && selectedTarget.IsDefault:
		lines = append(lines, s.HealthWarn.Render(fmt.Sprintf("▲ %d commit(s) behind %s — pull first or enable Force push.", selectedBranch.Behind, selectedTarget.DisplayRef())))
	case hasTarget && !selectedTarget.IsDefault && selectedTarget.RemoteBranch != groveapp.PushLocalBranchName(selectedBranch):
		lines = append(lines, s.Muted.Render(fmt.Sprintf("Pushes '%s' to '%s' without changing upstream tracking.", selectedBranch.Name, selectedTarget.DisplayRef())))
	}

	actionHint := "Enter push"
	if ps.forcePush {
		actionHint = "Enter force push"
	}
	activeRow := ps.row
	if ps.row >= 2 {
		activeRow++ // skip hairline rule between route block and options
	}
	return "Push", ctx, lines, activeRow, "j/k move · ←/→ choose · Space toggle · " + actionHint + " · Esc cancel"
}
