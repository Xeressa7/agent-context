// Package timer registers the periodic background run with the operating
// system: a systemd user timer on Linux, Task Scheduler on Windows.
package timer

import (
	"os"
	"os/exec"
)

// Job is the command to run every two minutes, for the current user only.
type Job struct {
	Exe  string
	Args []string
}

const name = "agent-memory-sync"

// system is what the installers touch; tests replace it.
type system struct {
	configDir string // systemd user unit root
	user      string
	run       func(name string, args ...string) (string, error)
}

func realSystem() system {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if home, err := os.UserHomeDir(); err == nil && dir == "" {
		dir = home + "/.config"
	}
	return system{configDir: dir, user: currentUser(), run: runCommand}
}

func runCommand(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	hide(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Install registers the job, or updates it when it differs. With dry set it
// only says what it would do. The report lines are for the user.
func Install(job Job, dry bool) ([]string, error) { return install(realSystem(), job, dry) }

// Remove unregisters the job; a missing one is not an error.
func Remove(dry bool) ([]string, error) { return remove(realSystem(), dry) }
