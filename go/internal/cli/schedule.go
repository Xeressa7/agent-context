package cli

import (
	"path/filepath"
	"runtime"

	"github.com/Xeressa7/agent-context/go/internal/timer"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// ScheduleOptions configures `ctx schedule`.
type ScheduleOptions struct {
	Action string // install | remove
	Dry    bool
}

// tickCommand is what the operating system runs: the installed copy, not
// whichever binary happened to register it.
func tickCommand() timer.Job {
	exe := update.LiveInstalled()
	if exe == "" {
		exe = ctxWrapper()
		if runtime.GOOS == "windows" { // the wrapper is a shell script there
			exe = filepath.Join(filepath.Dir(exe), "ctx.exe")
		}
	}
	return timer.Job{Exe: exe, Args: []string{"tick"}}
}

// Schedule adds or removes the periodic background sync.
func Schedule(env Env, opts ScheduleOptions) int {
	var lines []string
	var err error
	switch opts.Action {
	case "install":
		lines, err = timer.Install(tickCommand(), opts.Dry)
	case "remove":
		lines, err = timer.Remove(opts.Dry)
	default:
		env.printf("HATA: ctx schedule install | remove\n")
		return 2
	}
	for _, l := range lines {
		env.printf("%s\n", l)
	}
	if err != nil {
		env.printf("HATA: %s\n", err)
		return 1
	}
	return 0
}
