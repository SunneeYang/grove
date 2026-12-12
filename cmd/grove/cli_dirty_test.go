package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIDirtyLinkedWorktreeAndUpstream(t *testing.T) {
	w := newTestWorkspace(t)
	group := filepath.Dir(w.clean)
	linked := filepath.Join(group, "linked-repo")
	ahead := filepath.Join(group, "ahead-repo")
	behind := filepath.Join(group, "behind-repo")
	for _, path := range []string{linked, ahead, behind} {
		seedRepo(t, w.svc, path)
	}

	tree := filepath.Join(t.TempDir(), "topic")
	runGitEnv(t, linked, nil, "worktree", "add", "-b", "topic", tree)
	writeFile(t, tree, "untracked.txt", "linked only")
	runGitEnv(t, ahead, nil, "branch", "upstream")
	runGitEnv(t, ahead, nil, "commit", "--allow-empty", "-m", "ahead")
	runGitEnv(t, behind, nil, "checkout", "-b", "upstream")
	runGitEnv(t, behind, nil, "commit", "--allow-empty", "-m", "behind")
	runGitEnv(t, behind, nil, "checkout", "main")
	for _, path := range []string{ahead, behind} {
		runGitEnv(t, path, nil, "branch", "--set-upstream-to=upstream")
	}

	status := invoke(t, w.configPath, "status", "beta")
	dirty := invoke(t, w.configPath, "dirty", "beta")
	assertContains(t, status, "4 repos · 3 dirty · 5 wt", "clean-repo")
	assertContains(t, dirty, "3 repos · 3 dirty · 4 wt")
	if strings.Contains(dirty, "clean-repo") {
		t.Errorf("clean repo matched dirty filter:\n%s", dirty)
	}
	for _, out := range []string{status, dirty} {
		assertContains(t, out, "linked-repo", "ahead-repo", "behind-repo", "↑1", "↓1")
		for line := range strings.SplitSeq(out, "\n") {
			if strings.Contains(line, "linked-repo") {
				assertContains(t, strings.Join(strings.Fields(line), " "), "main – – 2wt ● ●")
			}
		}
	}
}
