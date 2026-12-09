package gitflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestDetectAndInit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	defaults := model.GitFlowConfig{
		ProductionBranch: "main", DevelopBranch: "develop", FeaturePrefix: "feature/", ReleasePrefix: "release/", HotfixPrefix: "hotfix/",
	}
	if got, err := f.service.Detect(ctx, f.repo); err != nil || got != defaults {
		t.Fatalf("default config = %+v, err = %v", got, err)
	}
	f.git("branch", "-m", "master")
	defaults.ProductionBranch = "master"
	if got, err := f.service.Detect(ctx, f.repo); err != nil || got != defaults {
		t.Fatalf("master config = %+v, err = %v", got, err)
	}
	f.git("config", "gitflow.branch.master", "master")
	f.git("config", "gitflow.prefix.feature", "work/")
	defaults.FeaturePrefix = "work/"
	if got, err := f.service.Detect(ctx, f.repo); err != nil || got != defaults {
		t.Fatalf("partial config = %+v, err = %v", got, err)
	}
	defaults.DevelopBranch = "integration"
	defaults.ReleasePrefix = "ship/"
	defaults.HotfixPrefix = "fix/"
	if err := f.service.Init(ctx, f.repo, defaults); err != nil {
		t.Fatal(err)
	}
	defaults.Initialized = true
	if got, err := f.service.Detect(ctx, f.repo); err != nil || got != defaults {
		t.Fatalf("initialized config = %+v, err = %v", got, err)
	}
	if got := f.git("config", "--local", "--get-regexp", `^gitflow\.`); !strings.Contains(got, "gitflow.prefix.versiontag ") {
		t.Fatalf("empty tag prefix missing from config: %q", got)
	}
	if f.git("rev-parse", "refs/heads/master") != f.git("rev-parse", "refs/heads/integration") ||
		f.git("branch", "--show-current") != "master" {
		t.Fatal("Init did not create integration from master or changed the checkout")
	}
	f.git("switch", "integration")
	head := f.commit("integration.txt", "preserve existing develop")
	if err := f.service.Init(ctx, f.repo, defaults); err != nil || f.git("rev-parse", "refs/heads/integration") != head {
		t.Fatalf("reinitializing an existing develop branch: %v", err)
	}
}

func TestInitRejectsUnbornProductionAndInvalidConfig(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cfg := f.defaults()
	for _, invalid := range []func(*model.GitFlowConfig){
		func(c *model.GitFlowConfig) { c.ProductionBranch = "" },
		func(c *model.GitFlowConfig) { c.DevelopBranch = "-bad" },
		func(c *model.GitFlowConfig) { c.DevelopBranch = c.ProductionBranch },
		func(c *model.GitFlowConfig) { c.FeaturePrefix = "" },
		func(c *model.GitFlowConfig) { c.ReleasePrefix = "bad prefix/" },
		func(c *model.GitFlowConfig) { c.HotfixPrefix = "bad*/" },
		func(c *model.GitFlowConfig) { c.TagPrefix = "-v" },
	} {
		bad := cfg
		invalid(&bad)
		if err := f.service.Init(t.Context(), f.repo, bad); err == nil {
			t.Errorf("Init accepted %+v", bad)
		}
	}
	cfg.ProductionBranch = "missing"
	if err := f.service.Init(t.Context(), f.repo, cfg); err == nil || !strings.Contains(err.Error(), "production branch") {
		t.Fatalf("init with missing production = %v", err)
	}
	f.git("switch", "--orphan", "unborn")
	cfg.ProductionBranch = "unborn"
	if err := f.service.Init(t.Context(), f.repo, cfg); err == nil || !strings.Contains(err.Error(), "has no commits") {
		t.Fatalf("init with unborn production = %v", err)
	}
	if f.hasRef("refs/heads/develop") || f.defaults().Initialized {
		t.Fatal("failed initialization created refs or configured Git Flow")
	}
}

func TestMatchBranch(t *testing.T) {
	t.Parallel()
	s := NewService(nil, nil)
	cfg := model.GitFlowConfig{FeaturePrefix: "feature/", ReleasePrefix: "feature/release/", HotfixPrefix: "hotfix/"}
	for _, tc := range []struct {
		branch string
		kind   model.GitFlowKind
		short  string
	}{
		{"feature/team/fix", model.FlowFeature, "team/fix"},
		{"feature/release/v1", model.FlowRelease, "v1"},
		{"hotfix/urgent", model.FlowHotfix, "urgent"},
		{"develop", "", ""},
		{"feature/", "", ""},
		{"origin/feature/remote", "", ""},
	} {
		kind, short, ok := s.MatchBranch(cfg, tc.branch)
		if kind != tc.kind || short != tc.short || ok != (tc.kind != "") {
			t.Errorf("match %q = %q, %q, %v", tc.branch, kind, short, ok)
		}
	}
	if _, _, ok := s.MatchBranch(model.GitFlowConfig{}, "any"); ok {
		t.Error("empty prefixes matched an arbitrary branch")
	}
}

func TestStartAndFinish(t *testing.T) {
	for _, tc := range []struct {
		kind model.GitFlowKind
		opts FinishOptions
	}{
		{model.FlowFeature, FinishOptions{DeleteBranch: true}},
		{model.FlowRelease, FinishOptions{DeleteBranch: true, TagMessage: "Release notes"}},
		{model.FlowHotfix, FinishOptions{DeleteBranch: true}},
		{model.FlowHotfix, FinishOptions{NoTag: true}},
	} {
		t.Run(fmt.Sprintf("%s/no-tag=%t", tc.kind, tc.opts.NoTag), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			cfg := f.init()
			f.git("switch", "develop")
			f.commit("dev.txt", "develop only")
			f.git("switch", "main")
			prodSHA := f.commit("prod.txt", "production only")
			prefix, base := prefixAndBase(cfg, tc.kind)
			baseSHA := f.git("rev-parse", "refs/heads/"+base)
			name, full := "1.2.3", prefix+"1.2.3"
			start, err := f.service.Start(t.Context(), f.repo, tc.kind, full)
			if err != nil || start.Target != full || f.git("branch", "--show-current") != full || f.git("rev-parse", "HEAD") != baseSHA {
				t.Fatalf("start = %+v, err = %v", start, err)
			}
			tip := f.commit("topic.txt", string(tc.kind))
			result, err := f.service.Finish(t.Context(), f.repo, tc.kind, name, tc.opts)
			if err != nil || result.Target != full || result.HasConflicts || f.git("branch", "--show-current") != "develop" {
				t.Fatalf("finish = %+v, err = %v", result, err)
			}
			if f.hasRef("refs/heads/"+full) == tc.opts.DeleteBranch {
				t.Errorf("topic branch presence = %v after finish", !tc.opts.DeleteBranch)
			}
			if got := f.git("rev-parse", "refs/heads/develop^2"); got != tip {
				t.Errorf("develop second parent = %s, want %s", got, tip)
			}
			tag := "refs/tags/v" + name
			if tc.kind == model.FlowFeature {
				if f.hasRef(tag) || f.git("rev-parse", "refs/heads/main") != prodSHA {
					t.Fatal("feature finish changed production or created a tag")
				}
				return
			}
			if got := f.git("rev-parse", "refs/heads/main^2"); got != tip {
				t.Errorf("production second parent = %s, want %s", got, tip)
			}
			if tc.opts.NoTag {
				if f.hasRef(tag) {
					t.Fatal("NoTag created a tag")
				}
				return
			}
			if f.git("rev-parse", tag+"^{}") != f.git("rev-parse", "refs/heads/main") {
				t.Fatal("tag does not point to the production merge")
			}
			if tc.opts.TagMessage != "" {
				if f.git("cat-file", "-t", tag) != "tag" || !strings.HasSuffix(f.git("cat-file", "-p", tag), tc.opts.TagMessage) {
					t.Fatal("release tag is missing its annotation")
				}
			} else if f.git("cat-file", "-t", tag) != "commit" {
				t.Fatal("hotfix tag should be lightweight")
			}
		})
	}
}

func TestFinishConflictStopsAtTheFailedMerge(t *testing.T) {
	for _, tc := range []struct {
		kind     model.GitFlowKind
		conflict string
	}{
		{model.FlowFeature, "develop"},
		{model.FlowRelease, "main"},
		{model.FlowHotfix, "develop"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.init()
			ctx := t.Context()
			f.git("switch", tc.conflict)
			target := f.commit("base.txt", "target edit")
			if tc.kind == model.FlowFeature {
				f.git("switch", "main")
				f.git("branch", "-f", "develop", "main")
			}
			start, err := f.service.Start(ctx, f.repo, tc.kind, "topic")
			if err != nil {
				t.Fatal(err)
			}
			f.commit("base.txt", "topic edit")
			if tc.kind == model.FlowFeature {
				f.git("branch", "-f", "develop", target)
			}
			opts := FinishOptions{DeleteBranch: true, TagMessage: "Release notes"}
			result, err := f.service.Finish(ctx, f.repo, tc.kind, "topic", opts)
			if err == nil || !result.HasConflicts || !slices.Equal(result.ConflictFiles, []string{"base.txt"}) ||
				f.git("branch", "--show-current") != tc.conflict || f.git("rev-parse", "HEAD") != target ||
				!f.hasRef("refs/heads/"+start.Target) {
				t.Fatalf("finish conflict = %+v, err = %v", result, err)
			}
			f.git("rev-parse", "MERGE_HEAD")
			tag := "refs/tags/vtopic"
			if f.hasRef(tag) != (tc.kind == model.FlowHotfix) {
				t.Fatalf("tag presence = %v at %s conflict", f.hasRef(tag), tc.kind)
			}
			if tc.kind == model.FlowHotfix {
				tagID := f.git("rev-parse", tag)
				f.write("base.txt", "resolved back merge")
				f.git("add", "--", "base.txt")
				f.git("commit", "--no-edit")
				if _, err := f.service.Finish(ctx, f.repo, tc.kind, "topic", opts); err != nil ||
					f.hasRef("refs/heads/"+start.Target) || f.git("rev-parse", tag) != tagID {
					t.Fatalf("retry after back-merge conflict = %v", err)
				}
			}
		})
	}
}

func TestFinishRejectsDirtyTreeAndExistingTag(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.init()
	ctx := t.Context()
	for _, name := range []string{"", "release/", "release/-bad", "two words", "with\ttab", "bad..name"} {
		if _, err := f.service.Start(ctx, f.repo, model.FlowRelease, name); err == nil {
			t.Errorf("start accepted %q", name)
		}
	}
	if _, err := f.service.Start(ctx, f.repo, model.GitFlowKind("unknown"), "topic"); err == nil {
		t.Fatal("start accepted unknown kind")
	}
	if _, err := f.service.Start(ctx, f.repo, model.FlowRelease, "topic"); err != nil {
		t.Fatal(err)
	}
	f.commit("release.txt", "topic work")
	f.git("config", "status.showUntrackedFiles", "no")
	f.write("untracked.txt", "local work")
	if _, err := f.service.Finish(ctx, f.repo, model.FlowRelease, "topic", FinishOptions{}); !errors.Is(err, ErrDirtyWorkingTree) ||
		f.git("branch", "--show-current") != "release/topic" {
		t.Fatalf("finish with dirty tree = %v", err)
	}
	if err := os.Remove(filepath.Join(f.repo, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	prod := f.git("rev-parse", "refs/heads/main")
	f.git("tag", "--no-sign", "vtopic", prod)
	if _, err := f.service.Finish(ctx, f.repo, model.FlowRelease, "topic", FinishOptions{}); err == nil ||
		!strings.Contains(err.Error(), "already exists") || f.git("rev-parse", "refs/heads/main") != prod {
		t.Fatalf("finish with existing tag = %v", err)
	}
}

type fixture struct {
	t       *testing.T
	repo    string
	runner  *gitexec.Runner
	service *Service
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	runner := gitexec.NewRunner(2)
	f := fixture{t: t, repo: t.TempDir(), runner: runner, service: NewService(runner, eventbus.New())}
	f.git("init", "--initial-branch=main", "--template=")
	f.git("config", "user.name", "Grove Test")
	f.git("config", "user.email", "grove@example.test")
	f.git("config", "commit.gpgSign", "false")
	f.git("config", "tag.gpgSign", "false")
	f.git("config", "rerere.enabled", "false")
	f.commit("base.txt", "initial")
	return f
}

func (f fixture) git(args ...string) string {
	f.t.Helper()
	out, err := f.runner.Run(f.t.Context(), f.repo, args...)
	if err != nil {
		f.t.Fatalf("git %q: %v (%s)", args, err, out)
	}
	return strings.TrimSuffix(out, "\n")
}

func (f fixture) write(path, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, path), []byte(content+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) commit(path, content string) string {
	f.t.Helper()
	f.write(path, content)
	f.git("add", "--", path)
	f.git("commit", "-m", content)
	return f.git("rev-parse", "HEAD")
}

func (f fixture) hasRef(ref string) bool {
	f.t.Helper()
	exists, err := f.service.refExists(f.t.Context(), f.repo, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return exists
}

func (f fixture) defaults() model.GitFlowConfig {
	f.t.Helper()
	cfg, err := f.service.Detect(f.t.Context(), f.repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return cfg
}

func (f fixture) init() model.GitFlowConfig {
	f.t.Helper()
	cfg := f.defaults()
	cfg.TagPrefix = "v"
	if err := f.service.Init(f.t.Context(), f.repo, cfg); err != nil {
		f.t.Fatal(err)
	}
	return cfg
}

func TestConcurrentDetectPerRepoLock(t *testing.T) {
	t.Parallel()
	f1 := newFixture(t)
	f2 := newFixture(t)
	svc := NewService(gitexec.NewRunner(4), nil)
	var wg sync.WaitGroup
	for range 4 {
		for _, repo := range []string{f1.repo, f2.repo} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cfg, err := svc.Detect(t.Context(), repo)
				if err != nil || cfg.ProductionBranch != "main" {
					t.Errorf("Detect(%q) = %+v, err = %v", repo, cfg, err)
				}
			}()
		}
	}
	wg.Wait()
}
