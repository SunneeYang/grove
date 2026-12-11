package client

import (
	"context"
	"errors"
	"time"

	"grove/internal/app"
)

const (
	DefaultInitialBackoff = 1 * time.Second
	DefaultMaxBackoff     = 30 * time.Second
)

// ReconnectConfig configures ReconnectLoop with exponential backoff.
type ReconnectConfig struct {
	InitialBackoff time.Duration // default 1s
	MaxBackoff     time.Duration // default 30s
	Connect        func(ctx context.Context) (*Session, *app.Services, error)
	OnConnected    func(sess *Session, svc *app.Services)
	OnDisconnected func(err error, nextDelay time.Duration)
}

// NextBackoff returns the next exponential backoff duration capped at maxBackoff.
func NextBackoff(current, initial, maxBackoff time.Duration) time.Duration {
	if initial <= 0 {
		initial = DefaultInitialBackoff
	}
	if maxBackoff <= 0 {
		maxBackoff = DefaultMaxBackoff
	}
	if maxBackoff < initial {
		maxBackoff = initial
	}
	if current <= 0 {
		return initial
	}
	next := current * 2
	if next > maxBackoff {
		return maxBackoff
	}
	return next
}

// ReconnectLoop repeatedly connects and monitors remote sessions using exponential
// backoff (1s -> 2s -> 4s -> ... -> 30s cap) until ctx is cancelled.
func ReconnectLoop(ctx context.Context, cfg ReconnectConfig) error {
	if cfg.Connect == nil {
		return errors.New("reconnect loop requires Connect function")
	}
	initial := cfg.InitialBackoff
	if initial <= 0 {
		initial = DefaultInitialBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = DefaultMaxBackoff
	}
	if maxBackoff < initial {
		maxBackoff = initial
	}

	backoff := initial
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		sess, svc, err := cfg.Connect(ctx)
		if err == nil && sess != nil {
			backoff = initial
			if cfg.OnConnected != nil {
				cfg.OnConnected(sess, svc)
			}
			select {
			case <-sess.Done():
				err = sess.Err()
			case <-ctx.Done():
				_ = sess.Close()
				return ctx.Err()
			}
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if cfg.OnDisconnected != nil {
			cfg.OnDisconnected(err, backoff)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
		backoff = NextBackoff(backoff, initial, maxBackoff)
	}
}
