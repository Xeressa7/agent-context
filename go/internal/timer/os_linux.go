package timer

import "os/exec"

func hide(*exec.Cmd)      {}
func currentUser() string { return "" }

func install(s system, job Job, dry bool) ([]string, error) { return installSystemd(s, job, dry) }
func remove(s system, dry bool) ([]string, error)           { return removeSystemd(s, dry) }
