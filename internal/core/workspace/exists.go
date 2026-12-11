package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

// CheckPathExists reports whether path exists on the local filesystem.
func (s *Service) CheckPathExists(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if path == "" {
		return false, nil
	}
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}
