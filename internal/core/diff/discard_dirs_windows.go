//go:build windows

package diff

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func pruneEmptyParents(root *os.Root, paths []string) {
	for _, path := range paths {
		for dir := filepath.Dir(filepath.FromSlash(path)); dir != "."; dir = filepath.Dir(dir) {
			info, err := root.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil || !info.IsDir() {
				break
			}
			// os.Root.Remove refuses non-empty directories and prevents symlink/junction escapes.
			err = root.Remove(dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				break
			}
		}
	}
}
