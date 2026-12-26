package update

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func buildCtx(t *testing.T, dir string, b Build) string {
	t.Helper()
	const pkg = "github.com/Xeressa7/agent-context/go/internal/update"
	out := filepath.Join(dir, "ctx-"+strconv.Itoa(b.Number)+exeSuffix(runtime.GOOS))
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags",
		"-X "+pkg+".stampBuild="+strconv.Itoa(b.Number)+" -X "+pkg+".stampCommit="+b.Commit+" -X "+pkg+".stampTime="+b.Time,
		"-o", out, "github.com/Xeressa7/agent-context/go/cmd/ctx")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, raw)
	}
	return out
}

// The real binary, installed by itself, replaced while it is running.
func TestEndToEndUpdateWhileRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary twice")
	}
	dir, home := t.TempDir(), t.TempDir()
	// Built before HOME changes: Go would put its read-only module cache there.
	five, six := buildCtx(t, dir, testBuild(5)), buildCtx(t, dir, testBuild(6))
	env := append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "XDG_DATA_HOME=", "XDG_CONFIG_HOME=",
		"CTX_GLOBAL=off", "CTX_NO_UPDATE=1")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")

	install := func(exe string) {
		t.Helper()
		cmd := exec.Command(exe, "install")
		cmd.Env = env
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("install: %v\n%s", err, raw)
		}
	}
	install(five)
	live := LiveInstalled()
	if live != filepath.Join(home, ".local", "share", AppDir, "bin", BinaryName+exeSuffix(runtime.GOOS)) {
		t.Fatalf("live = %q", live)
	}

	// A hook waits for its stdin: that keeps the old binary running.
	running := exec.Command(live, "hook", "prompt")
	running.Env = env
	stdin, err := running.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- running.Wait() }()

	if runtime.GOOS == "windows" { // the updated binary brings its own launcher
		if err := os.WriteFile(LiveCommand(), []byte("#!/bin/sh\nexit 9\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(six)
	if err != nil {
		t.Fatal(err)
	}
	s := publish(t, 6, raw)
	u := updaterFor(t, s, testBuild(5))
	u.live, u.exe = live, live
	if b, updated, err := u.apply(context.Background(), true); err != nil || !updated || b.Number != 6 {
		t.Fatalf("apply = %+v %v %v", b, updated, err)
	}
	if b, err := Probe(context.Background(), live); err != nil || b != testBuild(6) {
		t.Errorf("live = %+v %v", b, err)
	}
	if runtime.GOOS == "windows" {
		if got, _ := os.ReadFile(LiveCommand()); string(got) != launcher {
			t.Errorf("launcher not refreshed:\n%s", got)
		}
	}
	select {
	case err := <-exited:
		t.Fatalf("the running process must survive the swap: %v", err)
	default:
	}
	io.WriteString(stdin, "{}")
	stdin.Close()
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("old process: %v", err)
		}
	case <-time.After(20 * time.Second):
		running.Process.Kill()
		t.Error("old process did not finish")
	}

	// A later run removes what the running process kept open.
	s.Config.Handler = http.NotFoundHandler()
	if _, _, err := u.apply(context.Background(), false); err == nil {
		t.Error("a 404 must be reported")
	}
	assertLive(t, u, 6)

	// Reinstalling over a live install works too.
	install(five)
	assertLive(t, u, 5)
}
