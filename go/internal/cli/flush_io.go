package cli

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// errFlushLockTimeout is a sentinel rather than a plain message so callers can
// recover: a digest's filename already carries its content hash, so writing
// it un-locked is safe.
var errFlushLockTimeout = errors.New("kilit bekleme süresi doldu")

// Lock the directory, not the inode replaced by rename. Never steal a lock.
func withFlushLock(dir string, write func() error) (err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		unlock, errLock := tryFlushLock(dir)
		if errLock != nil {
			return errLock
		}
		if unlock != nil {
			defer func() { err = errors.Join(err, unlock()) }()
			return write()
		}
		if time.Now().After(deadline) {
			return errFlushLockTimeout
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Readers see either the old file or a complete private replacement.
func writeFlushFile(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ctx-flush-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
