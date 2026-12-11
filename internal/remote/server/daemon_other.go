//go:build !unix

package server

import (
	"context"
	"errors"
	"io"

	"grove/internal/config"
)

// DefaultSocketPath is unsupported on non-Unix platforms.
func DefaultSocketPath() (string, error) {
	return "", errors.New("unix socket daemon is not supported on this platform")
}

// ServeDaemon is unsupported on non-Unix platforms.
func ServeDaemon(_ context.Context, _ *config.Config, _ string) error {
	return errors.New("unix socket daemon is not supported on this platform")
}

// BridgeOrServeStdio falls back directly to standalone in-process RPC serving on non-Unix platforms.
func BridgeOrServeStdio(ctx context.Context, cfg *config.Config, rw io.ReadWriteCloser, _ string, requestedRoots []string) error {
	return serveStandalone(ctx, cfg, rw, requestedRoots)
}
