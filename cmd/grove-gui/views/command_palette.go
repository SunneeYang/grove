package views

import (
	"cmp"
	"path/filepath"

	"grove/cmd/grove-gui/theme"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func newCommandPaletteState() *command.State {
	st := command.NewState()
	st.Label = "Command Palette"
	st.Placeholder = "Jump to repository, branch, worktree, or command…"
	st.EmptyText = "No matching commands or targets"
	st.Width = 580
	st.Height = 360
	return st
}

var buildPaletteItems = buildCommandPaletteItems

func commandPaletteModal(read func() *ViewModel, _ func() theme.Palette, act Actions, splits *SplitState) {
	if splits == nil || splits.commandPalette == nil {
		return
	}
	type paletteData struct {
		items    []command.Item
		handlers map[string]func()
	}
	type paletteKey struct {
		open         bool
		sidebarRev   uint64
		refsRev      uint64
		shortcutsRev uint64
		extLabels    [3]string
	}
	closedData := &paletteData{}
	var lastKey paletteKey
	var lastData *paletteData
	var lastHandlers map[string]func()
	built := ui.NewMemo(func() *paletteData {
		if !splits.commandPalette.Open.Get() {
			return closedData
		}
		vm := read()
		key := paletteKey{
			open:         true,
			sidebarRev:   vm.SidebarRevision,
			refsRev:      vm.RefsRevision,
			shortcutsRev: vm.ShortcutsRevision,
			extLabels:    vm.ExternalMenuLabels(),
		}
		if lastData != nil && key.sidebarRev != 0 && key.refsRev != 0 && key.shortcutsRev != 0 && key == lastKey {
			return lastData
		}
		items, handlers := buildPaletteItems(vm, splits, read, act)
		lastKey = key
		lastHandlers = handlers
		lastData = &paletteData{items: items, handlers: handlers}
		return lastData
	})
	command.Palette(splits.commandPalette, func() []command.Item {
		return built.Get().items
	}, func(id string) {
		safeCall(lastHandlers[id])
	})
}

func buildCommandPaletteItems(vm *ViewModel, splits *SplitState, read func() *ViewModel, act Actions) ([]command.Item, map[string]func()) {
	if vm == nil {
		vm = &ViewModel{}
	}
	resolved := ResolveShortcutsFor(vm)
	seen := make(map[string]bool)
	handlers := make(map[string]func())
	var items []command.Item

	add := func(it command.Item, run func()) {
		if it.ID == "" || seen[it.ID] {
			return
		}
		seen[it.ID] = true
		items = append(items, it)
		handlers[it.ID] = run
	}

	// Repositories
	for _, group := range vm.Groups {
		for _, repo := range group.Repos {
			if repo.Path == "" {
				continue
			}
			repoPath := repo.Path
			repoName := cmp.Or(repo.Name, filepath.Base(repoPath))
			branch := repo.Branch
			if repo.Detached || branch == "" {
				branch = shortDetached(repo.HeadSHA)
			}
			detail := branch
			if repo.Group != "" {
				detail = repo.Group + " · " + branch
			}
			add(command.Item{
				ID:       "repo:" + repoPath,
				Title:    repoName,
				Detail:   detail,
				Keywords: "repo repository switch " + repo.Group + " " + branch + " " + repoPath,
			}, func() {
				if act.SelectRepo != nil {
					act.SelectRepo(repoPath)
				}
			})
		}
	}

	// Linked worktrees
	for _, group := range vm.Groups {
		for _, repo := range group.Repos {
			repoPath := repo.Path
			repoName := cmp.Or(repo.Name, filepath.Base(repoPath))
			for _, wt := range repo.Worktrees {
				if wt.IsMain || wt.IsPrunable || wt.Path == "" {
					continue
				}
				wtPath := wt.Path
				branchLabel := wt.Branch
				if wt.IsDetached || branchLabel == "" {
					branchLabel = shortDetached(wt.HeadSHA)
				}
				add(command.Item{
					ID:       "wt:" + wtPath,
					Title:    repoName + " / " + branchLabel,
					Detail:   "Worktree · " + filepath.Base(wtPath),
					Keywords: "worktree wt " + repoName + " " + branchLabel + " " + wtPath,
				}, func() {
					if act.SelectWorktree != nil {
						act.SelectWorktree(repoPath, wtPath)
					}
				})
			}
		}
	}

	// Local & remote branches of the active repository
	for _, branch := range vm.Branches {
		b := branch
		ref := b.FullRef
		if ref == "" {
			if b.Name == "" {
				continue
			}
			if b.IsRemote {
				ref = "refs/remotes/" + b.Name
			} else {
				ref = "refs/heads/" + b.Name
			}
		}
		name := cmp.Or(b.Name, ref)
		detail := "Branch"
		if b.IsCurrent {
			detail = "Current branch"
		} else if b.IsRemote {
			detail = "Remote branch"
		}
		jumpRef := cmp.Or(b.FullRef, ref)
		add(command.Item{
			ID:       "branch:" + ref,
			Title:    name,
			Detail:   detail,
			Keywords: "branch jump ref " + name,
		}, func() {
			if act.JumpToRef != nil {
				act.JumpToRef(jumpRef, b.HeadSHA)
			}
		})
		if !b.IsCurrent && !b.IsRemote {
			add(command.Item{
				ID:       "checkout:" + ref,
				Title:    "Checkout " + name,
				Detail:   "Checkout branch",
				Keywords: "checkout switch branch " + name,
			}, func() {
				if act.ActivateRef != nil {
					act.ActivateRef(b)
				} else if act.SwitchBranch != nil {
					act.SwitchBranch(b.Name)
				}
			})
		}
	}

	// Actionable workspace commands
	for _, c := range WorkspaceCommands(splits, read, act) {
		if c.ID == "" || c.Label == "" || c.ID == CmdCommandPalette {
			continue
		}
		run := c.Run
		add(command.Item{
			ID:       "cmd:" + c.ID,
			Title:    c.Label,
			Detail:   c.Menu,
			Keywords: c.Menu + " " + c.Label + " " + c.ID,
			Shortcut: resolved.Binding(c.ID),
		}, run)
	}

	// Appearance quick switches
	for _, choice := range [][2]string{
		{"system", "System"},
		{"light", "Light"},
		{"dark", "Dark"},
	} {
		mode, label := choice[0], choice[1]
		add(command.Item{
			ID:       "theme:" + mode,
			Title:    "Appearance: " + label,
			Detail:   "Theme",
			Keywords: "theme appearance dark light system",
		}, func() {
			if act.SetAppearance != nil {
				act.SetAppearance(mode)
			}
		})
	}

	return items, handlers
}
