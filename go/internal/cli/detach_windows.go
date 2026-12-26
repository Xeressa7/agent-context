package cli

import (
	"os/exec"
	"syscall"
)

// detach gives the child its own hidden console: with none at all, every git
// it starts would open a visible window.
func detach(cmd *exec.Cmd) {
	const createNoWindow, newProcessGroup = 0x08000000, 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | newProcessGroup}
}
