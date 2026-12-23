//go:build !unix && !windows

package workspace

import "os"

func tryLockFile(*os.File) (bool, error) { return true, nil }

func unlockFile(*os.File) {}
