package main

import (
	"os"
	"testing"
)

// The global layer is off for the suite: a developer's real personal memory
// must never leak into a run.
func TestMain(m *testing.M) {
	os.Setenv("CTX_GLOBAL", "off")
	os.Exit(m.Run())
}
