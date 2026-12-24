//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package cli

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// FIFO/ozel dosya transcript olarak verilince kanca acilisi bloke etmemeli;
// regular dosya ayni sekilde calismaya devam eder.
func TestHookFlushSkipsFIFOTranscript(t *testing.T) {
	repo := hookArea(t)
	fifo := filepath.Join(t.TempDir(), "kaynak.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	env, out, _ := testEnv()
	done := make(chan int, 1)
	go func() {
		done <- HookFlush(env, FlushOptions{Repo: repo, Transcript: fifo, Tool: "claude", Reason: "sessionend"})
	}()
	select {
	case code := <-done:
		if code != 0 || out.Len() != 0 {
			t.Fatalf("FIFO: exit %d out %q", code, out.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FIFO transcript kancayi blokladi")
	}
	if got := len(pendingDigests(filepath.Join(repo, "..", "mem"))); got != 0 {
		t.Errorf("FIFO'dan dokum yazilmamali: %d", got)
	}

	tr := filepath.Join(t.TempDir(), "normal.jsonl")
	writeJSONL(t, tr, []string{
		`{"type":"user","message":{"content":"selam"}}`,
		`{"type":"assistant","message":{"content":"ok"}}`,
	})
	env2, _, _ := testEnv()
	if code := HookFlush(env2, FlushOptions{Repo: repo, Transcript: tr, Tool: "claude", Reason: "sessionend"}); code != 0 {
		t.Fatalf("regular dosya: exit %d", code)
	}
	if got := len(pendingDigests(filepath.Join(repo, "..", "mem"))); got != 1 {
		t.Errorf("regular dosya dokumlenmeli: %d", got)
	}
}
