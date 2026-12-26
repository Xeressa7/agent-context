package cli

import (
	"os"
	"testing"
	"time"
)

// TestMain pins the review-due clock one week after the fixtures' fixed
// `updated: 2026-08-13`, so the suite does not start failing as the calendar
// moves on. It also switches the global layer off: a developer's real personal
// memory (~/.config/agent-context/config.yaml) must never leak into a run;
// tests that want one set CTX_GLOBAL themselves.
func TestMain(m *testing.M) {
	os.Setenv("CTX_GLOBAL", "off")
	launchSync = func(delay, wait time.Duration) {} // no test starts a process
	checkNow = func() time.Time { return time.Date(2026, 8, 20, 12, 0, 0, 0, time.Local) }
	os.Exit(m.Run())
}
