package server

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"grove/internal/config"
	"grove/internal/core/workspace"
	"grove/internal/remote/pathguard"
)

const daemonDrainTimeout = 5 * time.Second

// DetectDaemonManaged returns "systemd" when running under systemd supervision
// (INVOCATION_ID or NOTIFY_SOCKET set), otherwise "self".
func DetectDaemonManaged() string {
	if strings.TrimSpace(os.Getenv("INVOCATION_ID")) != "" ||
		strings.TrimSpace(os.Getenv("NOTIFY_SOCKET")) != "" {
		return "systemd"
	}
	return "self"
}

func rootsCover(serverRoots, requestedRoots []string) bool {
	if len(requestedRoots) == 0 {
		return true
	}
	if len(serverRoots) == 0 {
		return false
	}
	g, err := pathguard.New(serverRoots)
	if err != nil {
		return false
	}
	for _, req := range requestedRoots {
		if _, err := g.AllowRepo(req); err == nil {
			continue
		}
		if pathWithinRoots(g, req) {
			continue
		}
		return false
	}
	return true
}

func serveStandalone(ctx context.Context, cfg *config.Config, rw io.ReadWriteCloser, requestedRoots []string) error {
	appCfg := config.Default()
	if cfg != nil {
		cp := cfg.Clone()
		appCfg = &cp
	}
	if len(requestedRoots) > 0 {
		appCfg.Roots = append([]string(nil), requestedRoots...)
	}

	h, err := NewHandler(Config{
		AppConfig:     appCfg,
		LockedRoots:   false,
		DaemonManaged: DetectDaemonManaged(),
	})
	if err != nil {
		_ = rw.Close()
		return err
	}
	defer h.Close()

	if w, err := workspace.NewRepoWatcher(300*time.Millisecond, h.NotifyWatcherChange); err == nil && w != nil {
		h.SetWatcher(w)
		defer w.Close()
	}

	return h.ServeConn(ctx, rw)
}
