//go:build !windows && !linux

package syncer

import "os"

func exchange(slot, path string) error { return exchangeByRename(slot, path) }

func moveNoReplace(from, to string) error {
	if err := os.Link(from, to); err != nil {
		return err
	}
	return os.Remove(from)
}
