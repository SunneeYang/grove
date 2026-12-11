package ssh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
)

const maxStderrBytes = 64 * 1024

// CommandResult holds stdout and stderr captured from a short-lived command.
type CommandResult struct {
	Stdout []byte
	Stderr []byte
}

// CommandRunner abstracts process execution so tests can inject fake SSH behavior.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error)
	Start(ctx context.Context, name string, args []string) (*SessionPipe, error)
}

// SessionPipe wraps an SSH stdio RPC session (stdin/stdout) plus bounded stderr diagnostics.
type SessionPipe struct {
	stdout io.ReadCloser
	stdin  io.WriteCloser
	stderr *stderrBuffer
	wait   func() error
	kill   func() error

	stderrDone chan struct{}
	closeOnce  sync.Once
	closeErr   error
}

// NewSessionPipe creates a SessionPipe from raw streams and process lifecycle hooks.
func NewSessionPipe(stdout io.ReadCloser, stdin io.WriteCloser, stderr io.Reader, wait, kill func() error) *SessionPipe {
	buf := &stderrBuffer{limit: maxStderrBytes}
	done := make(chan struct{})
	if stderr != nil {
		go func() {
			defer close(done)
			_, _ = io.Copy(buf, stderr)
		}()
	} else {
		close(done)
	}
	return &SessionPipe{
		stdout:     stdout,
		stdin:      stdin,
		stderr:     buf,
		wait:       wait,
		kill:       kill,
		stderrDone: done,
	}
}

func (p *SessionPipe) Read(b []byte) (int, error) {
	if p == nil || p.stdout == nil {
		return 0, io.EOF
	}
	return p.stdout.Read(b)
}

func (p *SessionPipe) Write(b []byte) (int, error) {
	if p == nil || p.stdin == nil {
		return 0, io.ErrClosedPipe
	}
	return p.stdin.Write(b)
}

// Stderr returns captured remote stderr diagnostics (bounded to 64 KiB).
func (p *SessionPipe) Stderr() string {
	if p == nil || p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}

// Close shuts down the stdio pipes and reaps the underlying SSH process.
func (p *SessionPipe) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		var errs []error
		if p.stdin != nil {
			if err := p.stdin.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
				errs = append(errs, err)
			}
		}
		if p.kill != nil {
			_ = p.kill()
		}
		if p.stdout != nil {
			if err := p.stdout.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
				errs = append(errs, err)
			}
		}
		if p.stderrDone != nil {
			<-p.stderrDone
		}
		if p.wait != nil {
			_ = p.wait()
		}
		p.closeErr = errors.Join(errs...)
	})
	return p.closeErr
}

type stderrBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *stderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *stderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if stdin != nil {
		cmd.Stdin = stdin
	}
	err := cmd.Run()
	return CommandResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, err
}

func (execRunner) Start(ctx context.Context, name string, args []string) (*SessionPipe, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	killFn := func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	return NewSessionPipe(stdout, stdin, stderr, cmd.Wait, killFn), nil
}
