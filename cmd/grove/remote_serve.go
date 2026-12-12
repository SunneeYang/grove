package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/remote/client"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

// peerAuthDirOverride lets tests isolate peer mTLS credentials without touching ~/.config/grove/remote_auth.
var peerAuthDirOverride string

type stdioReadWriteCloser struct {
	r         io.Reader
	w         io.Writer
	closeOnce sync.Once
	cancel    context.CancelFunc
}

func (s *stdioReadWriteCloser) Read(p []byte) (int, error) { return s.r.Read(p) }
func (s *stdioReadWriteCloser) Write(p []byte) (int, error) {
	// The daemon bridge copies directly to stdout without an RPC writer.
	if f, ok := s.w.(*os.File); ok {
		if err := f.SetWriteDeadline(time.Now().Add(rpc.DefaultWriteStallTimeout)); err != nil && !errors.Is(err, os.ErrNoDeadline) {
			return 0, err
		}
	}
	return s.w.Write(p)
}

func (s *stdioReadWriteCloser) Close() error {
	s.closeOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if c, ok := s.r.(io.Closer); ok {
			_ = c.Close()
		}
		if c, ok := s.w.(io.Closer); ok {
			_ = c.Close()
		}
	})
	return nil
}

func runRemoteServe(ctx context.Context, opts cliOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	cfg, err := loadConfig(opts.config)
	if err != nil {
		return err
	}

	if opts.protocolInfo {
		sockPath := opts.socket
		if sockPath == "" {
			if def, err := server.DefaultSocketPath(); err == nil {
				sockPath = def
			}
		}
		info := rpc.ProtocolInfo{
			Version:         groveSidecarVersion,
			ProtocolVersion: rpc.ProtocolVersion,
			DaemonManaged:   server.DetectDaemonManaged(),
			SocketPath:      sockPath,
			Roots:           cfg.Roots,
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(info)
	}

	if opts.daemon {
		return server.ServeDaemon(ctx, cfg, opts.socket)
	}

	if opts.stdio {
		stdioCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		rwc := &stdioReadWriteCloser{r: stdin, w: stdout, cancel: cancel}
		if stdin == os.Stdin && stdout == os.Stdout {
			if rwc.r, err = rpc.StdioFile(os.Stdin); err != nil {
				return err
			}
			if rwc.w, err = rpc.StdioFile(os.Stdout); err != nil {
				_ = rwc.Close()
				return err
			}
		}
		return server.BridgeOrServeStdio(stdioCtx, cfg, rwc, opts.socket, nil)
	}

	if len(opts.listenAddrs) > 0 {
		store, err := peer.OpenStore(peerAuthDirOverride)
		if err != nil {
			return fmt.Errorf("open peer auth store: %w", err)
		}
		host, err := server.NewPeerHost(server.PeerHostConfig{
			Config:  cfg,
			Store:   store,
			Version: groveSidecarVersion,
		})
		if err != nil {
			return err
		}
		defer host.Close()

		statuses, err := host.Start(opts.listenAddrs, cfg.RemoteServer.Port)
		for _, st := range statuses {
			if st.Active {
				_, _ = fmt.Fprintf(stderr, "grove remote-serve listening on %s (%s)\n", st.Address, host.Status().ServerFP)
			} else if st.Error != "" {
				_, _ = fmt.Fprintf(stderr, "grove remote-serve failed to bind %s: %s\n", st.Address, st.Error)
			}
		}
		if err != nil {
			return err
		}
		<-ctx.Done()
		return host.Stop()
	}

	return errors.New("remote-serve requires one of --stdio, --daemon, --listen, or --protocol-info; see grove --help")
}

func dialRemoteHostCLI(ctx context.Context, cfg *config.Config, hostID string, bus *eventbus.Bus) (*groveapp.Services, error) {
	var target *config.HostConfig
	for i := range cfg.Hosts {
		if cfg.Hosts[i].ID == hostID {
			target = &cfg.Hosts[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("remote host %q not found in config", hostID)
	}
	switch strings.ToLower(strings.TrimSpace(target.Kind)) {
	case config.HostKindPeer:
		if strings.TrimSpace(target.CertFingerprint) == "" {
			return nil, fmt.Errorf("peer host %q is missing cert_fingerprint in config", hostID)
		}
		store, err := peer.OpenStore(peerAuthDirOverride)
		if err != nil {
			return nil, fmt.Errorf("open peer auth store: %w", err)
		}
		pc, err := peer.NewClient(store)
		if err != nil {
			return nil, err
		}
		tlsConn, err := pc.Dial(ctx, target.Address, target.CertFingerprint)
		if err != nil {
			return nil, fmt.Errorf("connect to peer host %q (%s): %w", hostID, target.Address, err)
		}
		rpcConn := rpc.NewConn(tlsConn)
		_, svc, err := client.NewServices(rpcConn, client.ClientOptions{
			HostID:        target.ID,
			HostName:      target.Name,
			HostKind:      groveapp.HostKindPeer,
			Address:       target.Address,
			ClientVersion: groveSidecarVersion,
			Bus:           bus,
		})
		if err != nil {
			_ = rpcConn.Close()
			return nil, fmt.Errorf("handshake with peer host %q: %w", hostID, err)
		}
		return svc, nil
	case config.HostKindSSH:
		return nil, fmt.Errorf("ssh host %q is not supported by CLI --host yet", hostID)
	default:
		return nil, fmt.Errorf("unsupported host kind %q for host %q", target.Kind, hostID)
	}
}
