//go:build unix

package diff

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func pruneEmptyParents(root *os.Root, paths []string) {
	for _, path := range paths {
		for dir := filepath.Dir(filepath.FromSlash(path)); dir != "."; dir = filepath.Dir(dir) {
			parent, err := root.Open(filepath.Dir(dir))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				break
			}
			// Git cleans the selected file. Only remove directories that are still empty.
			err = unix.Unlinkat(int(parent.Fd()), filepath.Base(dir), unix.AT_REMOVEDIR)
			parent.Close()
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				break
			}
		}
	}
}
