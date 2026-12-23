//go:build windows || linux || darwin || freebsd || openbsd || netbsd || dragonfly

package cli

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestFlushLockSurvivesCrash(t *testing.T) {
	if dir := os.Getenv("CTX_TEST_LOCK_DIR"); dir != "" {
		unlock, err := tryFlushLock(dir)
		if err != nil || unlock == nil {
			t.Fatalf("child lock: %v", err)
		}
		os.Exit(0) // No deferred cleanup.
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFlushLockSurvivesCrash$")
	cmd.Env = append(os.Environ(), "CTX_TEST_LOCK_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	if err := withFlushLock(dir, func() error { return nil }); err != nil {
		t.Fatalf("abandoned lock: %v", err)
	}
}
