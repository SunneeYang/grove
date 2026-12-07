package main

import (
	"context"
	"errors"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

type dialog struct {
	kind     string
	repoPath string
	target   string
	input    string
	loading  bool
	index    int
	err      error

	trees        []model.WorktreeInfo
	newBranch    bool
	force        bool
	confirm      bool
	deleteBranch bool

	report  model.HealthReport
	options model.MaintenanceOptions
	results []string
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

func (m *app) openWorktrees(row repoRow) tea.Cmd {
	d := &dialog{kind: "worktrees", repoPath: row.repoPath(), loading: true}
	if row.tree != nil {
		d.target = row.tree.Path
	}
	m.dialog = d
	ctx, svc, path := m.ctx, m.svc.worktree, d.repoPath
	return func() tea.Msg {
		trees, err := svc.List(ctx, path)
		return worktreesMsg{d, trees, err}
	}
}

func (d *dialog) loadTrees(trees []model.WorktreeInfo, err error) {
	d.loading, d.trees, d.err = false, trees, err
	if index := slices.IndexFunc(trees, func(tree model.WorktreeInfo) bool { return tree.Path == d.target }); index >= 0 {
		d.index = index
	} else if len(trees) > 1 {
		d.index = 1
	}
}

func (m *app) openHealth(path string) tea.Cmd {
	d := &dialog{kind: "health", repoPath: path, loading: true, options: defaultMaintenance()}
	m.dialog = d
	ctx, svc := m.ctx, m.svc.health
	return func() tea.Msg {
		report, err := svc.CheckRepo(ctx, path)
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
		{"Prune LFS", &o.PruneLFS},
		{"Prune worktrees", &o.PruneWorktrees},
		{"Clean agent refs", &o.CleanAgentRefs},
		{"Pack refs and write commit graph", &o.PackRefs},
		{"Enable performance config", &o.EnablePerfConfig},
		{"Automatic GC", &o.GC},
		{"Dry run", &o.DryRun},
	}
}

func (m *app) maintain(d *dialog) tea.Cmd {
	opts, path, svc := d.options, d.repoPath, m.svc.health
	if !opts.PruneLFS && !opts.PruneWorktrees && !opts.CleanAgentRefs &&
		!opts.PackRefs && !opts.EnablePerfConfig && !opts.GC {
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
		return func() tea.Msg {
			lines, err := run(ctx)
			return actionMsg{origin: d, lines: lines, err: err}
		}
	}
	return m.mutate(path, "Running maintenance…", d, run)
}

func (d *dialog) finish(msg actionMsg) {
	d.err = msg.err
	if errors.Is(msg.err, worktree.ErrWorktreeDirty) && d.kind == "worktrees" {
		d.trees[d.index].IsDirty = true
		d.force, d.confirm = false, true
		return
	}
	if msg.err != nil && len(msg.lines) == 0 && (d.kind == "commit" || d.kind == "create") {
		return
	}
	d.kind, d.results, d.index = "results", msg.lines, 0
}

func (m *app) dialogKey(key tea.KeyMsg) tea.Cmd {
	d := m.dialog
	if key.String() == "esc" && m.busy == "" {
		switch {
		case d.kind == "create":
			d.kind, d.input, d.err = "worktrees", "", nil
		case d.confirm:
			d.confirm, d.force, d.deleteBranch, d.err = false, false, false, nil
		default:
			m.dialog = nil
		}
		return nil
	}
	typing := d.kind == "create" || d.kind == "commit"
	if key.String() == "q" && !typing {
		return tea.Quit
	}
	if m.busy != "" || d.loading {
		return nil
	}

	switch d.kind {
	case "worktrees":
		return m.worktreeKey(d, key.String())
	case "create", "commit":
		switch key.String() {
		case "enter":
			if d.kind == "create" {
				return m.createWorktree(d)
			}
			return m.commit(d)
		case "tab":
			if d.kind == "create" {
				d.newBranch = !d.newBranch
			}
		default:
			d.input, d.err = editInput(d.input, key), nil
		}
	case "health":
		choices := d.maintenanceChoices()
		switch key.String() {
		case " ":
			value := choices[d.index].value
			*value = !*value
			d.err = nil
		case "enter":
			if d.report.Status != model.HealthError {
				return m.maintain(d)
			}
		default:
			d.move(key.String(), len(choices))
		}
	case "results":
		d.move(key.String(), len(d.results)+1)
	case "help":
		d.move(key.String(), len(helpLines))
	}
	return nil
}

func (m *app) worktreeKey(d *dialog, key string) tea.Cmd {
	if key == "c" && !d.confirm {
		d.kind, d.input, d.newBranch, d.err = "create", "", true, nil
		return nil
	}
	if len(d.trees) == 0 {
		return nil
	}
	tree := d.trees[d.index]
	if !d.confirm {
		if key == "enter" {
			if tree.IsMain {
				d.err = errors.New("Select a linked worktree to remove")
			} else {
				d.confirm, d.err = true, nil
			}
		} else if d.move(key, len(d.trees)) {
			d.err = nil
		}
		return nil
	}
	switch key {
	case "F":
		d.force, d.err = !d.force, nil
	case "b":
		if tree.IsMerged && !tree.IsDetached {
			d.deleteBranch = !d.deleteBranch
		}
	case "enter":
		if tree.IsDirty && !d.force {
			d.err = worktree.ErrWorktreeDirty
			return nil
		}
		return m.removeWorktree(d, tree)
	}
	return nil
}

func (d *dialog) move(key string, length int) bool {
	index := d.index
	switch key {
	case "j", "down":
		d.index = min(max(0, length-1), d.index+1)
	case "k", "up":
		d.index = max(0, d.index-1)
	}
	return index != d.index
}
