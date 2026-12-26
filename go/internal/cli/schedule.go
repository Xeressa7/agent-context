package cli

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/timer"
)

// ScheduleOptions configures `ctx schedule`.
type ScheduleOptions struct {
	Action string // install | remove
	Dry    bool
}

// tickCommand is what the operating system runs: the installed copy, not
// whichever binary happened to register it.
func tickCommand() timer.Job {
	name := "ctx"
	exe := ctxWrapper()
	if runtime.GOOS == "windows" {
		name = "ctx.exe"
		exe = filepath.Join(installRoot(), "bin", binName())
	}
	if live := filepath.Join(filepath.Dir(brain.StateDir()), "bin", name); fileExists(live) {
		exe = live // the live install directory wins over the source checkout
	}
	return timer.Job{Exe: exe, Args: []string{"tick"}}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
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
