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

	groveapp "grove/internal/app"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/workspace"
)

func main() {
	if handled, code := gitexec.RunAskPassHelper(os.Args[1:], os.Getenv, os.Stdout); handled {
		os.Exit(code)
	}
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
	if options.version {
		_, err := fmt.Fprintf(stdout, "grove v%s\n", buildinfo.NormalizedVersion())
		return err
	}
	// Non-interactive subcommands return before launching Bubble Tea so they never
	// perform background update checks or print update banners.
	if options.command == "serve" {
		return runServe(ctx, options.config, os.Stdin, stdout, os.Stderr)
	}
	if options.command == "remote-serve" {
		return runRemoteServe(ctx, options, os.Stdin, stdout, os.Stderr)
	}
	systemDark := lipgloss.HasDarkBackground()
	if options.command != "" {
		cfg, err := loadConfig(options.config)
		if err != nil {
			return err
		}
		applyAppearance(cfg.UI.Appearance, systemDark)
		bus := eventbus.New()
		var svc *groveapp.Services
		if options.host != "" && options.host != groveapp.LocalHostID {
			var cleanup func()
			svc, cleanup, err = dialHostForCLI(ctx, cfg, options.host, bus)
			if err != nil {
				return err
			}
			defer cleanup()
		} else {
			svc = groveapp.NewServices(cfg, bus)
		}
		defer svc.Close()
		return runCLI(ctx, svc, bus, options, stdout)
	}
	path, cfg, err := loadInteractiveConfig(options.config)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	_ = lipgloss.ColorProfile()
	applyAppearance(cfg.UI.Appearance, systemDark)
	bus := eventbus.New()
	m := newApp(ctx, cfg, groveapp.NewServices(cfg, bus), bus, options.group)
	defer func() {
		m.stopUpdateScheduler()
		m.stopAllRemote()
		m.svc.Close()
	}()
	defer cancel()
	m.output, m.configPath, m.systemDark = stdout, path, systemDark
	prog := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx), tea.WithOutput(stdout), tea.WithMouseCellMotion())
	m.setSendMsg(prog.Send)
	m.startUpdateScheduler()
	if askPass, err := gitexec.NewAskPassServer(m.newAskPassHandler(ctx, prog.Send)); err == nil && askPass != nil {
		m.svc.SetAskPass(askPass)
		defer askPass.Close()
	}
	watcher, err := workspace.NewRepoWatcher(300*time.Millisecond, func(path string) {
		prog.Send(watcherRepoMsg{hostID: groveapp.LocalHostID, path: path})
	})
	if err == nil && watcher != nil {
		m.setWatcher(watcher)
		defer func() {
			cancel()
			m.watchCoord.Close()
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
