package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Xeressa7/agent-context/go/internal/update"
)

// İndirme ve değiştirme go/internal/update'te testlidir. Buradaki testler ağa
// çıkmaz: test binary'si canlı kurulum değildir.

func TestSelfUpdateOutsideLiveInstall(t *testing.T) {
	fakeHome(t, t.TempDir())
	env, out, _ := testEnv()
	if code := SelfUpdate(env, SelfUpdateOptions{}); code != 2 || !strings.Contains(out.String(), "ctx install") {
		t.Errorf("exit = %d: %s", code, out.String())
	}
	env, out, _ = testEnv()
	if code := SelfUpdate(env, SelfUpdateOptions{Background: true}); code != 0 || out.Len() != 0 {
		t.Errorf("arka plan sessiz olmalı: %d %q", code, out.String())
	}
	t.Setenv("CTX_NO_UPDATE", "1")
	env, out, _ = testEnv()
	if code := SelfUpdate(env, SelfUpdateOptions{}); code != 0 || !strings.Contains(out.String(), "kapalı") {
		t.Errorf("exit = %d: %s", code, out.String())
	}
}

func TestVersionJSON(t *testing.T) {
	env, out, _ := testEnv()
	if code := Version(env, true); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var b update.Build
	if err := json.Unmarshal(out.Bytes(), &b); err != nil || b != update.Current() {
		t.Errorf("çıktı %q: %v", out.String(), err)
	}
}

func TestInstallThenHooksMoveInPlace(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	settings := filepath.Join(home, ".claude", "settings.json")
	if _, failed := installHooks(true); failed {
		t.Fatal("kurulum")
	}
	old := settingsCommands(t, home)
	if !strings.Contains(filepath.ToSlash(old), ".agent-context/bin/ctx") {
		t.Fatalf("canlı kurulum yokken sarmalayıcı kaydedilmeli: %s", old)
	}

	env, out, _ := testEnv()
	if code := Install(env); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	report, failed := installHooks(true)
	if failed || strings.Contains(strings.Join(report, "\n"), "eklendi") {
		t.Fatalf("eski kayıtlar yerinde güncellenmeli:\n%s", strings.Join(report, "\n"))
	}
	before := readFile(t, settings)
	if strings.Contains(before, ".agent-context") {
		t.Errorf("eski yol kaldı:\n%s", before)
	}
	if n := strings.Count(before, update.AppDir); n != len(hookEntries) {
		t.Errorf("canlı yol %d kez, %d beklenir:\n%s", n, len(hookEntries), before)
	}
	report, _ = installHooks(true)
	if strings.ContainsAny(strings.Join(report, "\n"), "+↻") || readFile(t, settings) != before {
		t.Errorf("ikinci koşum değiştirmemeli:\n%s", strings.Join(report, "\n"))
	}
}

func TestDoctorReportsLiveInstall(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	env, _, _ := testEnv()
	if warns := liveReport(env); len(warns) != 1 || !strings.Contains(warns[0].Msg, "ctx install") {
		t.Errorf("eksik kurulum uyarılmalı: %+v", warns)
	}

	if code := Install(env); code != 0 {
		t.Fatal("kurulum")
	}
	t.Setenv("CTX_TEST_ECHO", `{"build":58,"commit":"1a10b6c8"}`)
	writeFile(t, filepath.Join(home, ".local", "share", update.AppDir, "update-state.json"),
		`{"last_attempt":"2026-01-02T03:04:05Z","last_success":"2026-01-01T12:00:00Z","last_error":"HTTP 500"}`)
	env, out, _ := testEnv()
	warns := liveReport(env)
	if got := out.String(); !strings.Contains(got, "build 58 · 1a10b6c") || !strings.Contains(got, "2026-01-01") {
		t.Errorf("canlı build ve son denetim basılmalı: %q", got)
	}
	if len(warns) != 1 || !strings.Contains(warns[0].Msg, "HTTP 500") {
		t.Errorf("son hata uyarılmalı: %+v", warns)
	}

	t.Setenv("CTX_TEST_ECHO", "1") // 7 ile çıkar
	if warns := liveReport(env); len(warns) != 1 || !strings.Contains(warns[0].Msg, "binary çalışmadı") {
		t.Errorf("çalışmayan canlı binary uyarılmalı: %+v", warns)
	}
}
