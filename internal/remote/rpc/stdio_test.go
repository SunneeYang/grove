package rpc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type stdioPair struct {
	io.ReadCloser
	io.WriteCloser
}

func (p stdioPair) Close() error {
	return errors.Join(p.ReadCloser.Close(), p.WriteCloser.Close())
}

func TestStalledSubprocessStdio(t *testing.T) {
	if os.Getenv("GROVE_TEST_STDIO_CHILD") == "1" {
		in, err := StdioFile(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		out, err := StdioFile(os.Stdout)
		if err != nil {
			t.Fatal(err)
		}
		conn := NewConn(stdioPair{in, out}, WithWriteStallTimeout(200*time.Millisecond))
		payload := strings.Repeat("x", MaxControlFrameBytes-1024)
		for err == nil {
			err = conn.Notify("fill", payload)
		}
		<-conn.Done()
		if !errors.Is(err, ErrConnClosed) || !strings.Contains(conn.Err().Error(), "stalled") {
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStalledSubprocessStdio$")
	cmd.Env = append(os.Environ(), "GROVE_TEST_STDIO_CHILD=1")
	cmd.Stderr = os.Stderr
	// Keep stdin open and stdout unread so both child loops block in real pipe I/O.
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdoutPipe(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child failed to exit and reap cleanly: %v (%v)", err, ctx.Err())
	}
}
