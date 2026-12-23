//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package cli

import (
	"os"
	"path/filepath"
)

// Portable fallback: contention (including an abandoned lock) fails closed.
func tryFlushLock(dir string) (func() error, error) {
	path := filepath.Join(dir, ".ctx-flush.lock")
	if err := os.Mkdir(path, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return func() error { return os.Remove(path) }, nil
}
