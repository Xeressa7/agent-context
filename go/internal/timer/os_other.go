//go:build !windows && !linux

package timer

import (
	"errors"
	"os/exec"
)

func hide(*exec.Cmd)      {}
func currentUser() string { return "" }

// A launchd agent is not written yet; session hooks still sync there.
var errUnsupported = errors.New("bu isletim sisteminde zamanlayici desteklenmiyor")

func install(system, Job, bool) ([]string, error) { return nil, errUnsupported }
func remove(system, bool) ([]string, error)       { return nil, errUnsupported }
