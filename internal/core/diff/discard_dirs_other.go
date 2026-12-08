//go:build !unix

package diff

import "os"

// shortcut: leaves empty directories on non-Unix systems until a directory-only removal API is available.
func pruneEmptyParents(_ *os.Root, _ []string) {}
