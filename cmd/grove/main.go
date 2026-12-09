package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

type services struct {
	runner    *gitexec.Runner
	workspace *workspace.Service
	worktree  *worktree.Service
	branch    *branch.Service
	diff      *diff.Service
	history   *history.Service
	stash     *stash.Service
	gitflow   *gitflow.Service
	lfs       *lfs.Service
	health    *health.Service
	highlight *highlight.Highlighter
	bus       *eventbus.Bus
}

func (s services) close() {
	if s.runner != nil {
		s.runner.Close()
	}
}

func newServices(cfg *config.Config) services {
	return services{highlight: highlight.NewDefault(), bus: eventbus.New()}.withConfig(cfg)
}

func (old services) withConfig(cfg *config.Config) services {
	runner := gitexec.NewRunner(max(cfg.ScanConcurrency, cfg.FetchConcurrency))
	bus := old.bus
	trees := worktree.NewService(runner, cfg)
	svc := services{
		runner:    runner,
		workspace: workspace.NewService(runner, cfg, bus, trees),
		worktree:  trees,
		branch:    branch.NewService(runner, bus),
		gitflow:   gitflow.NewService(runner, bus),
		lfs:       lfs.NewService(runner, bus),
		health:    health.NewService(runner, cfg, bus),
		highlight: old.highlight,
		bus:       bus,
	}
	svc.diff = diff.NewService(runner, cfg, svc.highlight)
	svc.history = history.NewService(runner, cfg, svc.highlight)
	svc.stash = stash.NewService(runner, cfg, svc.highlight)
	return svc
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "grove:", terminalText(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	options, err := parseArgs(args)
	if err != nil {
		return err
	}
	if options.help {
		_, err := io.WriteString(stdout, usage)
		return err
	}
	systemDark := lipgloss.HasDarkBackground()
	if options.command != "" {
		cfg, err := loadConfig(options.config)
		if err != nil {
			return err
		}
		applyAppearance(cfg.UI.Appearance, systemDark)
		svc := newServices(cfg)
		defer svc.close()
		return runCLI(ctx, svc, options, stdout)
	}
	path, cfg, err := loadInteractiveConfig(options.config)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	_ = lipgloss.ColorProfile()
	applyAppearance(cfg.UI.Appearance, systemDark)
	m := newApp(ctx, cfg, newServices(cfg), options.group)
	defer func() { m.svc.close() }()
	defer cancel()
	m.output, m.configPath, m.systemDark = stdout, path, systemDark
	prog := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx), tea.WithOutput(stdout), tea.WithMouseCellMotion())
	watcher, err := workspace.NewRepoWatcher(300*time.Millisecond, func(path string) {
		prog.Send(watcherRepoMsg{path: path})
	})
	if err == nil && watcher != nil {
		m.watcher = watcher
		defer func() {
			cancel()
			watcher.Close()
		}()
	}
	finalModel, err := prog.Run()
	if fm, ok := finalModel.(*app); ok {
		m = fm
	}
	return err
}

func applyAppearance(mode string, systemDark bool) {
	dark := systemDark
	switch mode {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	lipgloss.DefaultRenderer().SetHasDarkBackground(dark)
}

func loadInteractiveConfig(path string) (string, *config.Config, error) {
	var err error
	if path == "" {
		path, err = config.DefaultPath()
	} else {
		path, err = expandConfigPath(path)
	}
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return "", nil, err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		cfg.Roots = nil
	} else if err != nil {
		return "", nil, err
	}
	return path, cfg, nil
}

func loadConfig(path string) (*config.Config, error) {
	if path == "" {
		return config.LoadDefault()
	}
	path, err := expandConfigPath(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return config.Load(path)
}

func expandConfigPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[1:])
	}
	return path, nil
}
