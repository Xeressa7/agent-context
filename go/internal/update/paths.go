// Package update keeps the live ctx binary current: where it lives, which
// build it is, and how a newer published build replaces it.
package update

import (
	"os"
	"path/filepath"
	"runtime"
)

// Product names. bin/ctx, bin/ctx.bat and templates/hooks/pre-commit spell the
// same live path; a rename has to touch them too.
const (
	AppDir     = "agent-memory"
	BinaryName = "ctx"
)

// LiveBinary is ${XDG_DATA_HOME:-~/.local/share}/agent-memory/bin/ctx[.exe],
// or "" when there is no home directory.
func LiveBinary() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, AppDir, "bin", BinaryName+exeSuffix(runtime.GOOS))
}

func exeSuffix(goos string) string {
	if goos == "windows" {
		return ".exe"
	}
	return ""
}

// isFile reports whether p is an existing regular file.
func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// LiveInstalled returns the live binary's path when it exists, else "".
func LiveInstalled() string {
	if p := LiveBinary(); p != "" && isFile(p) {
		return p
	}
	return ""
}

// liveCommand is the extensionless path beside live: the binary itself, or the
// launcher on Windows.
func liveCommand(live string) string {
	return filepath.Join(filepath.Dir(live), BinaryName)
}

// LiveCommand is the path hooks register, or "" without a live install.
func LiveCommand() string {
	if live := LiveBinary(); live != "" && isFile(liveCommand(live)) {
		return liveCommand(live)
	}
	return ""
}

func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}
