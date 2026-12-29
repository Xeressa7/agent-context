package brain

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
)

// makeLink creates a junction: unlike a symlink it needs no admin rights.
func makeLink(target, link string) error {
	if strings.ContainsAny(target+link, `"%`) {
		return errors.New("path cannot be passed to cmd safely")
	}
	cmd := exec.Command("cmd.exe")
	// The raw command line: Go's argument quoting is not cmd's.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000,
		CmdLine: `cmd.exe /d /v:off /c mklink /J "` + link + `" "` + target + `"`}
	return cmd.Run()
}
