//go:build !windows

package syncer

import "os"

// exchangeByRename is the portable form: the path is missing for an instant,
// but nothing is overwritten.
func exchangeByRename(slot, path string) error {
	old := slot + ".old"
	if err := os.Rename(path, old); err != nil {
		return err
	}
	if err := moveNoReplace(slot, path); err != nil {
		_ = moveNoReplace(old, path)
		return err
	}
	return os.Rename(old, slot)
}
