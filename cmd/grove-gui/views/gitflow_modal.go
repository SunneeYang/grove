package views

import (
	"cmp"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/gitflow"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func matchGitFlowBranch(cfg model.GitFlowConfig, name string) (model.GitFlowKind, string, bool) {
	// MatchBranch is pure and does not use the core service dependencies.
	return (&gitflow.Service{}).MatchBranch(cfg, name)
}

func gitFlowBranchInfo(cfg model.GitFlowConfig, kind model.GitFlowKind) (label, field, prefix, base string) {
	switch kind {
	case model.FlowRelease:
		return "Release", "Release version", cfg.ReleasePrefix, cfg.DevelopBranch
	case model.FlowHotfix:
		return "Hotfix", "Hotfix name", cfg.HotfixPrefix, cfg.ProductionBranch
	default:
		return "Feature", "Feature name", cfg.FeaturePrefix, cfg.DevelopBranch
	}
}

func gitFlowInitModal(read func() *ViewModel, initial *ViewModel, closeDialog func(), submit func(ActionInput)) func(theme.Palette) {
	cfg := initial.GitFlow
	if !cfg.Initialized {
		var main, master bool
		for _, b := range initial.Branches {
			main = main || !b.IsRemote && b.Name == "main"
			master = master || !b.IsRemote && b.Name == "master"
		}
		switch {
		case main && !master:
			cfg.ProductionBranch = "main"
		case master || !initial.BranchesLoading:
			cfg.ProductionBranch = "master"
		}
		cfg.ProductionBranch = cmp.Or(cfg.ProductionBranch, "master")
		cfg.DevelopBranch = cmp.Or(cfg.DevelopBranch, "develop")
		cfg.FeaturePrefix = cmp.Or(cfg.FeaturePrefix, "feature/")
		cfg.ReleasePrefix = cmp.Or(cfg.ReleasePrefix, "release/")
		cfg.HotfixPrefix = cmp.Or(cfg.HotfixPrefix, "hotfix/")
		cfg.TagPrefix = cmp.Or(cfg.TagPrefix, "v")
	}
	type field struct {
		label, hint string
		value       *ui.Signal[string]
	}
	fields := [][2]field{
		{{"Production branch", "master", ui.NewSignal(cfg.ProductionBranch)}, {"Development branch", "develop", ui.NewSignal(cfg.DevelopBranch)}},
		{{"Feature prefix", "feature/", ui.NewSignal(cfg.FeaturePrefix)}, {"Release prefix", "release/", ui.NewSignal(cfg.ReleasePrefix)}},
		{{"Hotfix prefix", "hotfix/", ui.NewSignal(cfg.HotfixPrefix)}, {"Version tag prefix", "e.g. v (optional)", ui.NewSignal(cfg.TagPrefix)}},
	}
	title, confirm := "Initialize Git Flow", "Initialize Git Flow"
	if cfg.Initialized {
		title, confirm = "Configure Git Flow", "Save Configuration"
	}
	repo := ""
	if initial.SelectedRepo != nil {
		repo = initial.SelectedRepo.Name
	}
	return func(p theme.Palette) {
		dialogHeader(p, title, repo, toneAccent, vecBranch, true, closeDialog)
		actionBody(p, read, func() {
			for _, row := range fields {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					for _, f := range row {
						ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(5)).Children(func() {
							sheetFieldLabel(p, f.label)
							ui.TextInput(f.value).Placeholder(f.hint).Label(f.label).Style(s.Width(s.Fill), sheetInputStyle(p))
						})
					}
				})
			}
			dialogNote(p, "Writes standard gitflow.* entries to repository .git/config.")
		})
		actionFooter(p, closeDialog, func() {
			value := func(row, col int) string { return strings.TrimSpace(fields[row][col].value.Get()) }
			input := model.GitFlowConfig{
				ProductionBranch: value(0, 0), DevelopBranch: value(0, 1),
				FeaturePrefix: value(1, 0), ReleasePrefix: value(1, 1),
				HotfixPrefix: value(2, 0), TagPrefix: value(2, 1),
			}
			modalActionButton(p, confirm, BtnPrimary, actionsBlocked(read()) || input.ProductionBranch == "" ||
				input.DevelopBranch == "" || input.ProductionBranch == input.DevelopBranch, func() {
				submit(ActionInput{FlowConfig: input})
			})
		})
	}
}

func gitFlowStartModal(read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) func(theme.Palette) {
	name := ui.NewSignal("")
	return func(p theme.Palette) {
		vm := read()
		kind, field, prefix, base := gitFlowBranchInfo(vm.GitFlow, d.FlowKind)
		dirty := len(vm.Changes) > 0 || checkedOutDirty(*vm)
		canSubmit := func() bool { return !actionsBlocked(read()) && !dirty && strings.TrimSpace(name.Get()) != "" }
		send := func() {
			if canSubmit() {
				submit(ActionInput{Text: name.Get()})
			}
		}
		title := "Start " + kind
		dialogHeader(p, title, "from "+base, toneAccent, vecBranch, false, closeDialog)
		dialogBody(p, read, true, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				sheetFieldLabel(p, field)
				ui.TextInput(name).Placeholder("Name").OnSubmit(send).AutoFocus().Label(field).
					Style(s.Width(s.Fill), sheetInputStyle(p))
			})
			dialogTargetCard(p, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text("Creates").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
					ui.Dynamic(func() {
						short := strings.TrimPrefix(strings.TrimSpace(name.Get()), prefix)
						Badge(p, prefix+cmp.Or(short, "<name>"), p.Accent, p.AccentSubtle, s.MaxWidth(240), s.Ellipsis("…"))
					})
					ui.Text("from "+base).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
				})
			})
			gitFlowDirtyWarning(p, dirty, "starting")
		})
		actionFooter(p, closeDialog, func() { modalActionButton(p, title, BtnPrimary, !canSubmit(), send) })
	}
}

func gitFlowFinishModal(read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) func(theme.Palette) {
	defaults := ui.Untrack(read).uiDefaults()
	remove, createTag, note := ui.NewSignal(defaults.GitFlowFinishDeleteBranch), ui.NewSignal(defaults.GitFlowFinishCreateTag), ui.NewSignal("")
	return func(p theme.Palette) {
		vm := read()
		cfg := vm.GitFlow
		kind, _, _, _ := gitFlowBranchInfo(cfg, d.FlowKind)
		title, branch := "Finish "+kind, d.Target.Name
		dirty := len(vm.Changes) > 0 || checkedOutDirty(*vm)
		versioned := d.FlowKind == model.FlowRelease || d.FlowKind == model.FlowHotfix
		tag := cfg.TagPrefix + d.FlowName
		dialogHeader(p, title, branch, toneAccent, vecBranch, false, closeDialog)
		dialogBody(p, read, true, func() {
			dialogTargetCard(p, func() {
				ui.Text("MERGE PLAN").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.LetterSpacing(.6), s.TextColor(p.TextMuted))
				ui.Text(func() string {
					plan := "Merge " + branch + " → " + cfg.DevelopBranch
					if versioned {
						plan = "Merge " + branch + " → " + cfg.ProductionBranch
						if createTag.Get() {
							plan += " → Tag " + tag
						}
						plan += " → Back-merge into " + cfg.DevelopBranch
					}
					if remove.Get() {
						plan += " → Delete " + branch
					}
					return plan
				}).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			})
			if versioned {
				ui.Checkbox(createTag, "Create tag").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				ui.Show(createTag.Get, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
							sheetFieldLabel(p, "Tag message (optional)").Style(s.Grow(1))
							Badge(p, tag, p.TagBadge, p.TagBadgeBg, s.MaxWidth(160), s.Ellipsis("…"))
						})
						ui.TextArea(note).Lines(2, 3).Placeholder("Release notes or tag annotation…").
							Label("Tag message").Style(sheetTextAreaStyle(p))
					})
				})
			}
			ui.Checkbox(remove, "Delete branch '"+branch+"' after finish").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			ui.Dynamic(func() {
				conflictCheckStatus(p, model.ConflictCheckMerge, model.MergeNoFF, read().ActionDialog)
			})
			gitFlowDirtyWarning(p, dirty, "finishing")
		})
		actionFooter(p, closeDialog, func() {
			modalActionButton(p, title, BtnPrimary, actionsBlocked(read()) || dirty, func() {
				message := note.Get()
				if strings.TrimSpace(message) == "" {
					message = ""
				}
				submit(ActionInput{Option: remove.Get(), CreateTag: versioned && createTag.Get(), SecondaryText: message})
			})
		})
	}
}

func gitFlowDirtyWarning(p theme.Palette, dirty bool, verb string) {
	if dirty {
		dialogCallout(p, toneWarn, "Working tree has uncommitted changes — commit or stash before "+verb+" a Git Flow branch.")
	}
}
