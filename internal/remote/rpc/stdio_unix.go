//go:build unix

package rpc

import (
	"os"

	"golang.org/x/sys/unix"
)

// StdioFile makes an inherited pipe or socket interruptible by Close.
func StdioFile(f *os.File) (*os.File, error) {
	info, err := f.Stat()
	if err != nil || info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return f, err
	}
	// Go only registers inherited descriptors with the poller if already nonblocking.
	fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}
