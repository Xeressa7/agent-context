package cli

import (
	"path/filepath"
	"syscall"
)

// Share-none belongs to the handle, so even a killed writer releases it.
func tryFlushLock(dir string) (func() error, error) {
	const (
		sharingViolation = syscall.Errno(32)
		deleteOnClose    = 0x04000000
	)
	path, err := syscall.UTF16PtrFromString(filepath.Join(dir, ".ctx-flush.lck"))
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(path, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, deleteOnClose, 0)
	if err == sharingViolation || err == syscall.ERROR_ACCESS_DENIED {
		// A file pending deletion can briefly report access denied.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return func() error { return syscall.CloseHandle(h) }, nil
}
