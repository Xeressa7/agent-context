//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// İzli dosyanın yerinde FIFO varsa presentTokens bloke olmadan atlar.
func TestPresentTokensSkipsFIFO(t *testing.T) {
	code := t.TempDir()
	gitOK(t, code, "init", "--quiet")
	writeFile(t, filepath.Join(code, "kaynak.py"), "x = 1\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, time.Now().Add(-time.Hour), "commit", "-qm", "ilk")

	fifo := filepath.Join(code, "kaynak.py")
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan map[string]bool, 1)
	go func() {
		done <- presentTokens([]codeRepo{{name: filepath.Base(code), dir: code}},
			map[string]bool{"kaynak_token": true})
	}()
	select {
	case present := <-done:
		if present["kaynak_token"] {
			t.Error("FIFO içeriği okunmamalı")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FIFO presentTokens'i blokladi")
	}
}
