package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/syncer"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

const (
	// syncEnv set to "off" stops every automatic sync (tests, CI).
	syncEnv = "CTX_SYNC"
	// sessionStartWait is how long a session start waits for fresh notes; the
	// sync goes on in the background after it.
	sessionStartWait = 5 * time.Second
	// slowPause is how long session starts skip waiting after a timeout.
	slowPause = 5 * time.Minute
	// noteDelay lets a burst of note edits end in one sync.
	noteDelay = 3 * time.Second
)

// SyncOptions configures `ctx sync`.
type SyncOptions struct {
	Quiet bool
	Delay time.Duration
}

func syncerOptions(memory string) syncer.Options {
	return syncer.Options{Dir: memory, Scan: scanFile, DirLock: withFlushLock,
		KeepDir: filepath.Join(brain.StateDir(), "held"),
		Overwrites: func(before, after []byte) bool {
			return len(overwrittenTours(string(before), string(after))) > 0
		}}
}

// runSync also corrects this machine's links when a project folder was renamed.
func runSync(so syncer.Options) (syncer.Status, error) {
	status, err := syncer.Run(so)
	brain.RepointAll(so.Dir, defaultMemoryDir)
	return status, err
}

// Sync brings the shared memory and its remote to the same state.
func Sync(env Env, opts SyncOptions) int {
	memory := store.GlobalMemory()
	if memory == "" {
		if !opts.Quiet {
			env.printf("HATA: %s.\n", store.ErrNoGlobal)
			return 2
		}
		return 0
	}
	time.Sleep(opts.Delay)
	so := syncerOptions(memory)
	so.Wait = 30 * time.Second
	status, err := runSync(so)
	if opts.Quiet {
		return 0 // the outcome is recorded; the health check and hooks show it
	}
	switch {
	case errors.Is(err, syncer.ErrNotSynced):
		env.printf("= uzak depo tanimli degil, esitlenecek bir sey yok\n")
		return 0
	case errors.Is(err, syncer.ErrBusy):
		env.printf("= baska bir esitleme suruyor\n")
		return 0
	case err != nil:
		env.printf("HATA: %s\n", err)
		return 1
	case status.Offline:
		env.printf("= uzak depoya ulasilamadi; sonra yeniden denenecek (%d commit bekliyor)\n", status.Unpushed)
	default:
		env.printf("✓ esitlendi\n")
	}
	for _, h := range status.Held {
		env.printf("⚠ gonderilmedi: %s\n", h)
	}
	return 0
}

// maybeUpdate is a variable so no test reaches the network.
var maybeUpdate = update.Maybe

// Tick is the periodic background run.
func Tick() int {
	if memory := store.GlobalMemory(); memory != "" && !syncOff() {
		_, _ = runSync(syncerOptions(memory)) // no waiting: a running sync does the work
	}
	maybeUpdate(context.Background())
	return 0
}

func syncOff() bool { return strings.EqualFold(strings.TrimSpace(os.Getenv(syncEnv)), "off") }

// scanFile is the gate for one file.
func scanFile(_ string, data []byte) []syncer.Reason {
	var out []syncer.Reason
	for _, h := range gateFindings(data) {
		kind := syncer.KindSecret
		if h.rule == nationalIDRule {
			kind = syncer.KindPersonal
		}
		out = append(out, syncer.Reason{Kind: kind, Text: h.rule, Value: digest(h.value)})
	}
	return out
}

// ---------------------------------------------------------------- triggers

// RepairShared puts a wiped folder of the shared memory back. It runs before
// every command: whatever reads or creates files next must find the real ones.
func RepairShared() {
	memory := store.GlobalMemory()
	if memory == "" {
		return
	}
	if dir := brain.Physical(memory); syncer.Configured(dir) && syncer.LooksWiped(dir) {
		so := syncerOptions(memory)
		so.Wait = 5 * time.Second
		_ = syncer.Repair(so)
	}
}

func canSync() bool {
	if syncOff() || os.Getenv(flushRecursionEnv) != "" {
		return false
	}
	memory := store.GlobalMemory()
	return memory != "" && syncer.Configured(brain.Physical(memory))
}

// requestSync starts a detached sync and returns at once.
func requestSync(delay time.Duration) {
	if canSync() {
		launchSync(delay, 0)
	}
}

// syncNow starts a detached sync and waits for it, but not longer than wait.
// After a wait that led nowhere the next session starts do not wait at all.
func syncNow(wait time.Duration) {
	if !canSync() {
		return
	}
	slow := filepath.Join(brain.Physical(store.GlobalMemory()), ".git", "ctx-sync-slow")
	if info, err := os.Stat(slow); err == nil {
		if age := time.Since(info.ModTime()); age >= 0 && age < slowPause {
			launchSync(0, 0)
			return
		}
	}
	if launchSync(0, wait) {
		_ = os.Remove(slow)
	} else {
		_ = os.WriteFile(slow, nil, 0o600)
	}
}

// launchSync reports whether the sync ended within wait. It is a variable so
// tests can observe triggers without a process.
var launchSync = func(delay, wait time.Duration) (finished bool) {
	exe, err := os.Executable()
	if err != nil {
		return true
	}
	name := strings.ToLower(filepath.Base(exe))
	if !strings.HasPrefix(name, "ctx") || strings.Contains(name, ".test") {
		return true // embedded in another program: never start that one again
	}
	if _, err := os.Stat(exe); err != nil { // replaced by an update meanwhile
		if exe = update.LiveInstalled(); exe == "" {
			return true
		}
	}
	cmd := exec.Command(exe, "sync", "--quiet", "--delay", delay.String())
	cmd.Dir = filepath.Dir(exe) // do not hold the project folder open
	detach(cmd)
	if cmd.Start() != nil {
		return true
	}
	if wait <= 0 {
		_ = cmd.Process.Release()
		return true
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(wait):
		return false
	}
}

// noteWritten reacts to a file tool that changed something in the shared
// memory: a project's first note gets its folder completed, and the change is
// sent on its way.
func noteWritten(cwd, file string) {
	memory := store.GlobalMemory()
	if memory == "" {
		return
	}
	rel, inside := brain.Within(memory, file)
	if !inside {
		return
	}
	adoptFirstNote(memory, cwd, rel)
	if canSync() && !recentlyRequested(memory) {
		launchSync(noteDelay, 0)
	}
}

// recentlyRequested: a sync that has not started yet will include this edit.
func recentlyRequested(memory string) bool {
	marker := filepath.Join(brain.Physical(memory), ".git", "ctx-sync-requested")
	if info, err := os.Stat(marker); err == nil {
		if age := time.Since(info.ModTime()); age >= 0 && age < noteDelay-time.Second {
			return true
		}
	}
	_ = os.WriteFile(marker, nil, 0o600)
	return false
}
