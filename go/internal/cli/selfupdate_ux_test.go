package cli

import (
	"runtime"
	"strings"
	"testing"
)

func TestSelfUpdateMessageUsesPlatformBinary(t *testing.T) {
	updateArea(t, "9.9.8", "9.9.9")
	env, out, _ := testEnv()
	if code := SelfUpdate(env, SelfUpdateOptions{}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	got := out.String()
	want := "bin/ctx.bin"
	if runtime.GOOS == "windows" {
		want = "bin/ctx.exe"
	}
	if !strings.Contains(got, want) {
		t.Errorf("derleme hedefi %q olmali:\n%s", want, got)
	}
	if strings.Contains(strings.ToLower(got), "python") {
		t.Errorf("Python atfi kalmamali:\n%s", got)
	}
	if !strings.Contains(got, "ctx doctor") {
		t.Errorf("bayatlik bilgisi ctx doctor'a yonlendirmeli:\n%s", got)
	}
}
