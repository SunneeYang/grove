package main

import (
	"testing"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
)

func TestV23SemanticFilterPreferencesPersistWithoutReload(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "semantic")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	writeFixture(t, repo, "code.go", "package sample\n\nconst  value  =  1\n")
	h.act.RefreshAll()
	h.await(t, "repository scan", func(vm views.ViewModel) bool { return !vm.Scanning && vm.TotalRepos == 1 })
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "working changes", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repo && hasFile(vm.Changes, "code.go", false)
	})
	h.act.SelectFile("code.go", false)
	h.await(t, "diff available", func(vm views.ViewModel) bool { return vm.CurrentDiff != nil && !vm.DiffEnhancing })
	revision := h.Snapshot().DiffRevision
	h.act.ToggleHideFormatting()
	h.act.ToggleIgnoreComments()
	h.act.ToggleShowInvisibles()
	h.act.ToggleWordWrap()
	h.await(t, "diff display preferences", func(vm views.ViewModel) bool {
		return vm.HideFormatting && vm.IgnoreComments && vm.ShowInvisibles && vm.WordWrap &&
			vm.Config.UI.HideFormatting && vm.Config.UI.IgnoreComments && vm.Config.UI.ShowInvisibles && vm.Config.UI.WordWrap
	})
	if got := h.Snapshot().DiffRevision; got != revision {
		t.Fatalf("presentation change reloaded diff: %d -> %d", revision, got)
	}
	h.Close()
	saved, err := config.Load(h.cfgPath)
	if err != nil || !saved.UI.HideFormatting || !saved.UI.IgnoreComments || !saved.UI.ShowInvisibles || !saved.UI.WordWrap {
		t.Fatalf("saved diff preferences = %+v, %v", saved, err)
	}
}
