//go:build !unix

package rpc

import "os"

// StdioFile uses the platform's native pipe cancellation on Close.
func StdioFile(f *os.File) (*os.File, error) { return f, nil }
