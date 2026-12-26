package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Xeressa7/agent-context/go/internal/update"
)

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, raw, 0o755); err != nil {
		t.Fatal(err)
	}
}

func shell(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh yok")
	}
	return sh
}

// runEcho runs a command whose ctx is the echoing test binary.
func runEcho(t *testing.T, name string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "CTX_TEST_ECHO=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

// Sarmalayıcılar: canlı kurulum varsa o, yoksa ya da CTX_DEV=1 ise checkout.
func TestWrappersPreferLiveInstall(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, ".agent-context", "bin")
	for _, name := range []string{"ctx", "ctx.bat"} {
		copyFile(t, filepath.Join("..", "..", "..", "bin", name), filepath.Join(bin, name))
	}
	wrappers := map[string][]string{"sh": {shell(t), filepath.ToSlash(filepath.Join(bin, "ctx"))}}
	if isWindows() {
		wrappers["bat"] = []string{filepath.Join(bin, "ctx.bat")}
	}
	check := func(stage, wantDir string) {
		t.Helper()
		for name, w := range wrappers {
			out, code := runEcho(t, w[0], append(w[1:], "search", "iki kelime")...)
			if wantDir == "" {
				if code != 127 {
					t.Errorf("%s/%s: exit = %d, 127 beklenir: %s", stage, name, code, out)
				}
				continue
			}
			if code != 7 || !strings.Contains(out, wantDir) || !strings.HasSuffix(strings.TrimSpace(out), "|search|iki kelime") {
				t.Errorf("%s/%s: exit = %d, çıktı %q", stage, name, code, out)
			}
		}
	}

	check("hiçbiri yok", "")
	copyFile(t, exe, filepath.Join(bin, binName()))
	check("yalnız checkout", "/.agent-context/bin/")
	copyFile(t, exe, update.LiveBinary())
	check("canlı", "/.local/share/agent-memory/bin/")
	t.Setenv("CTX_DEV", "1")
	check("CTX_DEV", "/.agent-context/bin/")
	t.Setenv("CTX_DEV", "")
	if err := os.Remove(filepath.Join(bin, binName())); err != nil {
		t.Fatal(err)
	}
	check("checkout derlenmemiş", "/.local/share/agent-memory/bin/")

	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	copyFile(t, exe, update.LiveBinary())
	check("XDG_DATA_HOME", filepath.ToSlash(filepath.Join(xdg, "agent-memory", "bin")))
}

// Windows'ta güncelleme iki adlandırma arasında ölürse kancanın çağırdığı yol
// yine çalışır.
func TestHookCommandSurvivesCrashedUpdate(t *testing.T) {
	if !isWindows() {
		t.Skip("Unix'te değiştirme tek adımdır")
	}
	sh := shell(t)
	fakeHome(t, t.TempDir())
	env, out, _ := testEnv()
	if code := Install(env); code != 0 {
		t.Fatal(out.String())
	}
	hook := hookCommand("index")
	if out, code := runEcho(t, sh, "-c", hook); code != 7 || !strings.HasSuffix(out, "/bin/ctx.exe|hook|index") {
		t.Fatalf("exit = %d: %s", code, out)
	}
	live := update.LiveBinary()
	writeFile(t, live+".1.old", "daha eski")
	if err := os.Rename(live, live+".2.old"); err != nil {
		t.Fatal(err)
	}
	if out, code := runEcho(t, sh, "-c", hook); code != 7 || !strings.HasSuffix(out, "/bin/ctx.exe.2.old|hook|index") {
		t.Errorf("exit = %d: %s", code, out)
	}
	if hookCommand("index") != hook {
		t.Error("yarım güncelleme kanca kaydını değiştirmemeli")
	}
}

// pre-commit yolu çalışma anında çözer: canlı → eski sarmalayıcı → atla.
func TestPreCommitResolvesAtRunTime(t *testing.T) {
	sh := shell(t)
	home := t.TempDir()
	fakeHome(t, home)
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	if _, failed := installQualityGate(mem, true); failed {
		t.Fatal("kurulum")
	}
	hook := filepath.Join(mem, ".githooks", "pre-commit")
	if strings.Contains(filepath.ToSlash(readFile(t, hook)), filepath.ToSlash(home)) {
		t.Fatal("kancaya makineye özgü yol yazılmamalı")
	}
	chdir(t, mem)

	if out, code := runEcho(t, sh, hook); code != 0 || !strings.Contains(out, "ATLANDI") {
		t.Errorf("ctx yok: exit = %d: %s", code, out)
	}
	writeFile(t, filepath.Join(home, ".agent-context", "bin", "ctx"), "echo ESKI \"$@\"\nexit 1\n")
	if out, code := runEcho(t, sh, hook); code != 1 || !strings.Contains(out, "ESKI validate --full --memory") {
		t.Errorf("eski yol: exit = %d: %s", code, out)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyFile(t, exe, update.LiveBinary())
	if out, code := runEcho(t, sh, hook); code != 1 ||
		!strings.Contains(out, "/agent-memory/bin/ctx") || !strings.Contains(out, "|validate|--full|--memory|") {
		t.Errorf("canlı yol: exit = %d: %s", code, out)
	}
}
