package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/memsync"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// When the shared memory is synced: pulled at session start, sent in the
// background at session end and between turns. CTX_SYNC=off stops all of it.

// sendGap is the least time between two sends within a session.
const sendGap = 10 * time.Minute

func syncedMemory() *memsync.Repo {
	memory := store.GlobalMemory()
	if memory == "" {
		return nil
	}
	return memsync.Open(memory, gateFindings)
}

// hookMemory is syncedMemory for hooks, nil when automatic sync is off.
func hookMemory() *memsync.Repo {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CTX_SYNC")), "off") || os.Getenv(flushRecursionEnv) != "" {
		return nil
	}
	return syncedMemory()
}

// HookSync runs after every agent turn: it prints nothing and does not wait.
func HookSync() int {
	if r := hookMemory(); r != nil && time.Since(r.State().Tried) > sendGap {
		launchSend()
	}
	return 0
}

// sendAtEnd starts the background send of a closing session.
func sendAtEnd() {
	if hookMemory() != nil {
		launchSend()
	}
}

// launchSend is a variable so no test starts a process.
var launchSend = func() {
	exe, err := os.Executable()
	if err != nil || !strings.HasPrefix(strings.ToLower(filepath.Base(exe)), "ctx") {
		return // embedded in another program: never start that one again
	}
	cmd := exec.Command(exe, "sync", "--quiet")
	cmd.Dir = filepath.Dir(exe) // do not hold the project folder open
	update.Detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// Sync is `ctx sync`: fetch and send now. Quiet is the background send.
func Sync(env Env, quiet bool) int {
	r := syncedMemory()
	if quiet {
		if r != nil {
			_, _ = r.Send() // the next session start tells what went wrong
		}
		return 0
	}
	if r == nil {
		env.printf("= uzak deposu olan bir ortak hafiza yok\n")
		return 0
	}
	state, err := r.Pull()
	if err == nil && state.Problem == "" && !state.Offline {
		state, err = r.Send()
	}
	for _, h := range state.Held {
		env.printf("⚠ gonderilmedi: %s (%s)\n", h.Path, h.Why)
	}
	switch {
	case err != nil:
		env.printf("HATA: %s\n", err)
	case state.Problem != "":
		env.printf("HATA: %s\n", state.Problem)
	case state.Offline:
		env.printf("= uzak depoya ulasilamadi; sonra yeniden denenecek\n")
		return 0
	default:
		env.printf("✓ esitlendi\n")
		return 0
	}
	return 1
}
