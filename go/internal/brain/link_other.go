//go:build !windows

package brain

import "os"

func makeLink(target, link string) error { return os.Symlink(target, link) }
