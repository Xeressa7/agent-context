package syncer

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	renameNoReplace = 1
	renameExchange  = 2
)

var renameat2Number = map[string]uintptr{"amd64": 316, "arm64": 276, "386": 353, "arm": 382, "riscv64": 276}

func renameat2(from, to string, flags uintptr) error {
	number, known := renameat2Number[runtime.GOARCH]
	if !known {
		return syscall.ENOSYS
	}
	a, err := syscall.BytePtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.BytePtrFromString(to)
	if err != nil {
		return err
	}
	cwd := -100 // AT_FDCWD
	if _, _, errno := syscall.Syscall6(number, uintptr(cwd), uintptr(unsafe.Pointer(a)),
		uintptr(cwd), uintptr(unsafe.Pointer(b)), flags, 0); errno != 0 {
		return errno
	}
	return nil
}

func unsupported(err error) bool {
	return err == syscall.EINVAL || err == syscall.ENOSYS || err == syscall.EPERM
}

// exchange swaps two files atomically: path always exists, and an edit that
// landed a moment ago ends up in slot instead of being overwritten.
func exchange(slot, path string) error {
	err := renameat2(slot, path, renameExchange)
	if unsupported(err) {
		return exchangeByRename(slot, path)
	}
	return err
}

// moveNoReplace fails when the destination exists.
func moveNoReplace(from, to string) error {
	err := renameat2(from, to, renameNoReplace)
	if unsupported(err) {
		if err = os.Link(from, to); err == nil {
			err = os.Remove(from)
		}
	}
	return err
}
