//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
)

// detach moves the child to its own session, so closing the terminal or the
// hook's process group does not stop it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
