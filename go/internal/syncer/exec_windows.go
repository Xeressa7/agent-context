package syncer

import (
	"os/exec"
	"syscall"
)

// hideWindow: a console program started without a console opens a visible one.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
