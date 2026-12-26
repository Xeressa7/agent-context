package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain pins the review-due clock one week after the fixtures' fixed
// `updated: 2026-08-13`, so the suite does not start failing as the calendar
// moves on. It also switches the global layer off: a developer's real personal
// memory (~/.config/agent-context/config.yaml) must never leak into a run;
// tests that want one set CTX_GLOBAL themselves.
//
// With CTX_TEST_ECHO set the test binary acts as an installed ctx: it prints
// where it ran from and its arguments, or CTX_TEST_ECHO itself unless it is "1".
func TestMain(m *testing.M) {
	switch echo := os.Getenv("CTX_TEST_ECHO"); echo {
	case "":
	case "1":
		exe, _ := os.Executable()
		fmt.Printf("%s|%s", filepath.ToSlash(exe), strings.Join(os.Args[1:], "|"))
		os.Exit(7)
	default:
		fmt.Println(echo)
		os.Exit(0)
	}
	os.Setenv("CTX_GLOBAL", "off")
	launchSync = func(delay, wait time.Duration) bool { return true } // no test starts a process
	maybeUpdate = func(context.Context) {}
	os.Unsetenv("CTX_NO_UPDATE")
	// A real live install must not be visible; fakeHome clears this.
	os.Setenv("XDG_DATA_HOME", filepath.Join(os.TempDir(), "ctx-test-no-data-home"))
	checkNow = func() time.Time { return time.Date(2026, 8, 20, 12, 0, 0, 0, time.Local) }
	os.Exit(m.Run())
}
