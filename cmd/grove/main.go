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

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

type services struct {
	workspace *workspace.Service
	worktree  *worktree.Service
	diff      *diff.Service
	health    *health.Service
	bus       *eventbus.Bus
}

func newServices(cfg *config.Config) services {
	runner := gitexec.NewRunner(max(cfg.ScanConcurrency, cfg.FetchConcurrency))
	bus := eventbus.New()
	trees := worktree.NewService(runner, cfg)
	return services{
		workspace: workspace.NewService(runner, cfg, bus, trees),
		worktree:  trees,
		diff:      diff.NewService(runner, cfg, highlight.NewDefault()),
		health:    health.NewService(runner, cfg, bus),
		bus:       bus,
	}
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
	cfg, err := loadConfig(options.config)
	if err != nil {
		return err
	}
	svc := newServices(cfg)
	if options.command != "" {
		return runCLI(ctx, svc, options, stdout)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = tea.NewProgram(newApp(ctx, cfg, svc, options.group),
		tea.WithAltScreen(), tea.WithContext(ctx), tea.WithOutput(stdout)).Run()
	return err
}

func loadConfig(path string) (*config.Config, error) {
	if path == "" {
		return config.LoadDefault()
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, path[1:])
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return config.Load(path)
}
