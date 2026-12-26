package syncer

import "syscall"

// tryLock: a share-none handle dies with its process, so a killed holder never
// leaves a stale lock.
func tryLock(path string) (func(), error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, 0, 0)
	if err == syscall.Errno(32) || err == syscall.ERROR_ACCESS_DENIED {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}
