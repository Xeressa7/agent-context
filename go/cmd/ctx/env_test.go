package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The global layer is off for the suite: a developer's real personal memory
// must never leak into a run.
func TestMain(m *testing.M) {
	os.Setenv("CTX_GLOBAL", "off")
	// A real live install must not be visible either.
	os.Setenv("XDG_DATA_HOME", filepath.Join(os.TempDir(), "ctx-test-no-data-home"))
	os.Exit(m.Run())
}
