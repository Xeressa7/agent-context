package syncer

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var replaceFileW = syscall.NewLazyDLL("kernel32.dll").NewProc("ReplaceFileW")

// exchange puts slot's content at path and leaves path's previous content in
// slot. ReplaceFile keeps the replaced file as a backup, so an edit that
// landed a moment ago is moved, never destroyed.
func exchange(slot, path string) error {
	backup := slot + ".old"
	p, err := syscall.UTF16PtrFromString(longPath(path))
	if err != nil {
		return err
	}
	s, err := syscall.UTF16PtrFromString(longPath(slot))
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(longPath(backup))
	if err != nil {
		return err
	}
	const ignoreMergeErrors, ignoreACLErrors = 2, 4
	ok, _, callErr := replaceFileW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(s)),
		uintptr(unsafe.Pointer(b)), ignoreMergeErrors|ignoreACLErrors, 0, 0)
	if ok == 0 {
		// Documented half-way failure: the original is in the backup and
		// nothing is at path. Put it back.
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			_ = moveNoReplace(backup, path)
		}
		return callErr
	}
	return moveNoReplace(backup, slot)
}

// moveNoReplace fails when the destination exists.
func moveNoReplace(from, to string) error {
	f, err := syscall.UTF16PtrFromString(longPath(from))
	if err != nil {
		return err
	}
	t, err := syscall.UTF16PtrFromString(longPath(to))
	if err != nil {
		return err
	}
	return syscall.MoveFile(f, t)
}

// longPath lifts the 260-character limit for direct system calls; the os
// package does the same for its own.
func longPath(p string) string {
	if len(p) < 240 || strings.HasPrefix(p, `\\`) || !filepath.IsAbs(p) {
		return p
	}
	return `\\?\` + filepath.Clean(p)
}
