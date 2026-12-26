package timer

import (
	"os"
	"os/exec"
	"syscall"
)

func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func currentUser() string {
	if d := os.Getenv("USERDOMAIN"); d != "" {
		return d + `\` + os.Getenv("USERNAME")
	}
	return os.Getenv("USERNAME")
}

func install(s system, job Job, dry bool) ([]string, error) { return installTask(s, job, dry) }
func remove(s system, dry bool) ([]string, error)           { return removeTask(s, dry) }
