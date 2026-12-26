package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSwapNeverRemovesLiveOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot replace a running executable in one step")
	}
	dir := t.TempDir()
	live, tmp := filepath.Join(dir, "ctx"), filepath.Join(dir, "new")
	os.WriteFile(live, []byte("old"), 0o755)
	os.WriteFile(tmp, []byte("new"), 0o755)
	calls := 0
	err := swap(tmp, live, func(from, to string) error {
		calls++
		err := os.Rename(from, to)
		if !isFile(live) {
			t.Error("the live binary went missing")
		}
		return err
	})
	if raw, _ := os.ReadFile(live); err != nil || calls != 1 || string(raw) != "new" {
		t.Errorf("err=%v calls=%d live=%q", err, calls, raw)
	}
}

// crash leaves what a death between the two renames leaves: only the .old
// file, from which the hook is now running.
func crash(t *testing.T, u *Updater) {
	t.Helper()
	old := u.live + ".1.old"
	if err := os.Rename(u.live, old); err != nil {
		t.Fatal(err)
	}
	u.exe = old
}

func TestCrashedSwapIsRestored(t *testing.T) {
	entries := map[string]func(*Updater){
		"apply":         func(u *Updater) { u.apply(context.Background(), true) },
		"maybeDetached": (*Updater).maybeDetached,
	}
	for name, run := range entries {
		t.Run(name, func(t *testing.T) {
			u := updaterFor(t, publish(t, 5, []byte("x")), testBuild(5))
			crash(t, u)
			unlock, err := lockLive(u.live)
			if err != nil {
				t.Fatal(err)
			}
			run(u)
			if isFile(u.live) {
				t.Error("an update in progress must not be disturbed")
			}
			unlock()
			run(u)
			assertLive(t, u, 5)
		})
	}
}

// `ctx tick` asks every two minutes.
func TestNotDueTouchesNothing(t *testing.T) {
	u := updaterFor(t, publish(t, 6, []byte("x")), testBuild(5))
	if err := writeState(u.live, State{LastAttempt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockLive(u.live)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, _, err := u.apply(context.Background(), true); err != nil {
		t.Errorf("the lock must not be needed: %v", err)
	}
}

func TestStateFileHeldForAMoment(t *testing.T) {
	u := updaterFor(t, publish(t, 6, fakeBinary(t, testBuild(6))), testBuild(5))
	if err := writeState(u.live, State{}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(statePath(u.live)) // Windows refuses to rename over it
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(150*time.Millisecond, func() { f.Close() })
	if _, updated, err := u.apply(context.Background(), true); err != nil || !updated {
		t.Errorf("updated=%v err=%v", updated, err)
	}
	if s := readState(u.live); s.LastSuccess.IsZero() || s.LastError != "" {
		t.Errorf("state = %+v", s)
	}
}

func TestFinishedSwapIsNotAFailure(t *testing.T) {
	u := updaterFor(t, publish(t, 6, fakeBinary(t, testBuild(6))), testBuild(5))
	// A non-empty directory in the state file's place fails every write.
	if err := os.MkdirAll(filepath.Join(statePath(u.live), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if b, updated, err := u.apply(context.Background(), false); err != nil || !updated || b.Number != 6 {
		t.Errorf("b=%v updated=%v err=%v", b, updated, err)
	}
	assertLive(t, u, 6)
	// Without a throttle record a background run must not hammer the server.
	if _, _, err := u.apply(context.Background(), true); err == nil || errors.Is(err, ErrNotLive) {
		t.Errorf("err = %v", err)
	}
}
