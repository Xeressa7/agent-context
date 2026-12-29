package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Bootstrap sözleri init'inkilerle aynı, artı: settings.json'a YALNIZ eksik
// kayıt eklenir; eski script kaydı yerinde güncellenir, ikinci kez eklenmez.

func bootstrapArea(t *testing.T) (home, proj string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	proj = filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeHome(t, home)
	chdir(t, proj)
	return home, proj
}

func settingsCommands(t *testing.T, home string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ayar map[string]any
	if err := json.Unmarshal(raw, &ayar); err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, g := range ayar["hooks"].(map[string]any)["SessionStart"].([]any) {
		for _, e := range g.(map[string]any)["hooks"].([]any) {
			parts = append(parts, e.(map[string]any)["command"].(string))
		}
	}
	return strings.Join(parts, " ")
}

func TestBootstrapRegistersHooks(t *testing.T) {
	home, proj := bootstrapArea(t)
	env, _, _ := testEnv()
	// Çıkış doctor'undur: taze bir kurulum kendi sağlık kontrolünden geçmeli.
	if code := Bootstrap(env, BootstrapOptions{InitOptions: InitOptions{Project: "deneme", Role: "current"}}); code != 0 {
		t.Fatalf("exit = %d, taze kurulumda doctor 0 dönmeli", code)
	}
	_ = proj
	komutlar := settingsCommands(t, home)
	for _, want := range []string{"hook index", "hook capture-check"} {
		if !strings.Contains(komutlar, want) {
			t.Errorf("%q kaydedilmemiş: %s", want, komutlar)
		}
	}
}

func TestBootstrapUpdatesLegacyEntryInPlace(t *testing.T) {
	home, _ := bootstrapArea(t)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"hooks": {"SessionStart": [{"hooks": [{"type": "command", `+
			`"command": "python \"/eski/ctx_index.py\"", "statusMessage": "benim"}]}]}}`)
	env, _, _ := testEnv()
	Bootstrap(env, BootstrapOptions{InitOptions: InitOptions{Project: "deneme", Role: "current"}})
	komutlar := settingsCommands(t, home)
	if strings.Count(komutlar, "hook index") != 1 {
		t.Errorf("kanca iki kez kayıtlı: %s", komutlar)
	}
	if strings.Contains(komutlar, "ctx_index.py") {
		t.Errorf("eski komut duruyor: %s", komutlar)
	}
}

func TestBootstrapSecondRunChangesNothing(t *testing.T) {
	home, proj := bootstrapArea(t)
	opts := BootstrapOptions{InitOptions: InitOptions{Project: "deneme", Role: "current"}}
	env, _, _ := testEnv()
	Bootstrap(env, opts)
	env2, out2, _ := testEnv()
	Bootstrap(env2, opts)
	got := out2.String()
	if !strings.Contains(got, "kayitli") {
		t.Errorf("ikinci koşum 'kayıtlı' demeli:\n%s", got)
	}
	if strings.Contains(got, "eklendi") || strings.Contains(got, "↻") {
		t.Errorf("ikinci koşum yazmamalı:\n%s", got)
	}
	_ = proj
	_ = home
}

func TestBootstrapKeepsUserSettings(t *testing.T) {
	home, _ := bootstrapArea(t)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"theme": "dark", "hooks": {"SessionStart": [{"hooks": [`+
			`{"type": "command", "command": "python benim_kancam.py"}]}]}}`)
	env, _, _ := testEnv()
	Bootstrap(env, BootstrapOptions{InitOptions: InitOptions{Project: "deneme", Role: "current"}})
	raw := readFile(t, filepath.Join(home, ".claude", "settings.json"))
	if !strings.Contains(raw, `"theme": "dark"`) {
		t.Errorf("ilgisiz ayar kayboldu:\n%s", raw)
	}
	if !strings.Contains(raw, "benim_kancam.py") || !strings.Contains(raw, "hook index") {
		t.Errorf("kanca birleşmesi yanlış:\n%s", raw)
	}
}

// The old sync script goes, whatever else shares its place stays.
func TestBootstrapReplacesOldSync(t *testing.T) {
	home, _ := bootstrapArea(t)
	path := filepath.Join(home, ".claude", "settings.json")
	writeFile(t, path, `{"hooks": {
		"SessionStart": [{"hooks": [{"type": "command", "command": "benim.sh"}, {"type": "command", "command": "sh \"$HOME/.memory/.sync/sync.sh\" start"}]}],
		"SessionEnd": [{"matcher": "x", "hooks": [{"type": "command", "command": "sh \"$HOME/.memory/.sync/sync.sh\" end"}]}]}}`)
	if report, failed := installHooks(true); failed {
		t.Fatal(report)
	}
	raw := readFile(t, path)
	if strings.Contains(raw, "sync.sh") || !strings.Contains(raw, "benim.sh") || strings.Contains(raw, `"x"`) ||
		!strings.Contains(raw, `"Stop"`) || strings.Count(raw, "hook sync") != 1 {
		t.Errorf("settings:\n%s", raw)
	}
	if installHooks(true); readFile(t, path) != raw {
		t.Error("the second run changed something")
	}
}

func TestBootstrapBrokenSettingsUntouched(t *testing.T) {
	home, _ := bootstrapArea(t)
	bozuk := "{ bu gecerli json degil"
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), bozuk)
	env, out, _ := testEnv()
	Bootstrap(env, optsOf("deneme"))
	if got := readFile(t, filepath.Join(home, ".claude", "settings.json")); got != bozuk {
		t.Errorf("bozuk ayar ezildi:\n%s", got)
	}
	if !strings.Contains(out.String(), "okunamadi") {
		t.Errorf("çıktı %q", out.String())
	}
}

func optsOf(proje string) BootstrapOptions {
	return BootstrapOptions{InitOptions: InitOptions{Project: proje, Role: "current"}}
}

// Eski Türkçe bayraklı kanca kaydı yerinde İngilizce bayraklıya çevrilir
// (ilk kelimeyle eşleşir), ikinci kez eklenmez.
func TestBootstrapRewritesOldTurkishFlagHooks(t *testing.T) {
	home, _ := bootstrapArea(t)
	eski := `"` + ctxWrapper() + `" hook flush --arac claude --sebep sessionend`
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"hooks": {"SessionEnd": [{"hooks": [{"type": "command", "command": `+jsonString(eski)+`}]}]}}`)
	env, _, _ := testEnv()
	Bootstrap(env, optsOf("deneme"))
	raw := readFile(t, filepath.Join(home, ".claude", "settings.json"))
	if strings.Contains(raw, "--arac") || strings.Contains(raw, "--sebep") {
		t.Errorf("eski bayraklar yerinde değişmeli:\n%s", raw)
	}
	if strings.Count(raw, "hook flush --tool claude --reason sessionend") != 1 {
		t.Errorf("tek ve İngilizce bayraklı kayıt beklenir:\n%s", raw)
	}
}

// Yabancı bir komutun içinde "hook index" geçmesi onu bizim kaydımız yapmaz:
// kullanıcının komutu korunur, bizimki ayrı eklenir, ikinci koşum dokunmaz.
func TestBootstrapPreservesForeignHookCommand(t *testing.T) {
	home, _ := bootstrapArea(t)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"hooks": {"SessionStart": [{"hooks": [{"type": "command", `+
			`"command": "mytool hook index --custom", "statusMessage": "benim"}]}]}}`)
	env, _, _ := testEnv()
	Bootstrap(env, optsOf("deneme"))
	komutlar := settingsCommands(t, home)
	if !strings.Contains(komutlar, "mytool hook index --custom") {
		t.Errorf("yabancı komut kayboldu: %s", komutlar)
	}
	if strings.Count(komutlar, hookCommand("index")) != 1 {
		t.Errorf("ctx kaydı bir kez eklenmeli (yabancı komut ezilmemeli): %s", komutlar)
	}
	if raw := readFile(t, filepath.Join(home, ".claude", "settings.json")); !strings.Contains(raw, `"statusMessage": "benim"`) {
		t.Errorf("yabancı kaydın alanları korunmalı:\n%s", raw)
	}
	// İkinci koşum idempotent: ne ekler ne günceller.
	env2, out2, _ := testEnv()
	Bootstrap(env2, optsOf("deneme"))
	got := out2.String()
	if strings.Contains(got, "eklendi") || strings.Contains(got, "↻") {
		t.Errorf("ikinci koşum yazmamalı:\n%s", got)
	}
	if komutlar := settingsCommands(t, home); strings.Count(komutlar, hookCommand("index")) != 1 {
		t.Errorf("ikinci koşumda kanca çoğaldı: %s", komutlar)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestBootstrapDryRunReportsSkillsAndWritesNone(t *testing.T) {
	_, proj := bootstrapArea(t)
	writeFile(t, filepath.Join(proj, ".agents", "skills", "ctx-yaz", "SKILL.md"), "---\nname: ctx-yaz\n---\n")
	opts := optsOf("deneme")
	opts.Dry = true
	env, out, _ := testEnv()
	Bootstrap(env, opts)
	got := out.String()
	for _, want := range []string{"ctx-yaz -> ctx-write", ".claude/skills/ctx-close/SKILL.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("kuru koşum %q raporlamalı:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(proj, ".agents", "skills", "ctx-yaz")); err != nil {
		t.Errorf("kuru koşum taşımamalı: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".claude")); !os.IsNotExist(err) {
		t.Errorf("kuru koşum .claude yazmamalı (err=%v)", err)
	}
}

// Bize ait olmayan pre-commit EZİLMEZ (şablondaki bir kelimeyi anmak sahiplik
// kanıtı değildir); işaretli ve eski işaretsiz ctx şablonu güncellenir; güncel
// dosya "=" raporlanır.
func TestQualityGatePreservesForeignAndUpdatesOwn(t *testing.T) {
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	hook := filepath.Join(mem, ".githooks", "pre-commit")
	// Yalnız `ctx validate --full` geçen kullanıcı kancası yabancıdır.
	yabanci := "#!/bin/sh\necho \"ctx validate --full\"\n"
	writeFile(t, hook, yabanci)
	report, failed := installQualityGate(mem, true)
	if failed {
		t.Errorf("yabancı dosyayı korumak hata değil: %v", report)
	}
	if got := readFile(t, hook); got != yabanci {
		t.Errorf("yabancı pre-commit ezildi:\n%s", got)
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "! .githooks/pre-commit mevcut (bize ait degil) — DOKUNULMADI") {
		t.Errorf("yabancı dosya raporlanmalı:\n%s", got)
	}

	// İşaretli ama farklı içerik güncellenir (başka bir başlık bile yeter).
	marked := "#!/bin/sh\n# ctx-owned: pre-commit v1\necho \"baska surum\"\n"
	writeFile(t, hook, marked)
	report, failed = installQualityGate(mem, true)
	want, _ := template("hooks/pre-commit")
	if failed {
		t.Errorf("işaretli dosya güncellenirken hata: %v", report)
	}
	if got := normalizeNewlines(readFile(t, hook)); got != normalizeNewlines(want) {
		t.Errorf("işaretli ctx şablonu güncellenmedi:\n%s", got)
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "+ .githooks/pre-commit") {
		t.Errorf("güncelleme raporlanmalı:\n%s", got)
	}

	// Eski, işaretsiz ctx şablonu: içerik eşitliğiyle tanınır. Sabit donmuştur;
	// değişirse sahadaki eski kancalar yabancı sayılır.
	eski := legacyPreCommit
	if sum := fmt.Sprintf("%x", sha256.Sum256([]byte(eski))); sum != "ff449866462939fc3c512d5a05d0bc4e0f8644e82bec338921953c6ff0c942ae" {
		t.Fatalf("legacyPreCommit değişmemeli: %s", sum)
	}
	writeFile(t, hook, eski)
	report, failed = installQualityGate(mem, true)
	if failed {
		t.Errorf("eski şablon güncellenirken hata: %v", report)
	}
	if got := normalizeNewlines(readFile(t, hook)); got != normalizeNewlines(want) {
		t.Errorf("eski ctx şablonu güncellenmedi:\n%s", got)
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "+ .githooks/pre-commit") {
		t.Errorf("güncelleme raporlanmalı:\n%s", got)
	}

	// Eşitse "=".
	report, _ = installQualityGate(mem, true)
	if got := strings.Join(report, "\n"); !strings.Contains(got, "= .githooks/pre-commit (guncel)") {
		t.Errorf("güncel dosya '=' demeli:\n%s", got)
	}
}

// matcher'sız kancalar, ilk grubun matcher'ı olsa bile kendi (matcher'sız)
// grubuna gider.
func TestMatcherlessHooksUseMatcherlessGroup(t *testing.T) {
	home, _ := bootstrapArea(t)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"hooks": {"SessionStart": [{"matcher": "resume", "hooks": [`+
			`{"type": "command", "command": "benim resume kancam"}]}]}}`)
	env, _, _ := testEnv()
	Bootstrap(env, optsOf("deneme"))
	raw := readFile(t, filepath.Join(home, ".claude", "settings.json"))
	var ayar struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(raw), &ayar); err != nil {
		t.Fatalf("ayar JSON: %v\n%s", err, raw)
	}
	groups := ayar.Hooks["SessionStart"]
	var resumeFound, plainFound bool
	for _, g := range groups {
		var komutlar []string
		for _, h := range g.Hooks {
			komutlar = append(komutlar, h.Command)
		}
		joined := strings.Join(komutlar, " ")
		switch g.Matcher {
		case "resume":
			resumeFound = true
			if joined != "benim resume kancam" {
				t.Errorf("resume grubuna yabancı kanca eklendi: %s", joined)
			}
		case "":
			if strings.Contains(joined, hookCommand("capture-check")) &&
				strings.Contains(joined, hookCommand("index")) {
				plainFound = true
			}
		}
	}
	if !resumeFound || !plainFound {
		t.Errorf("resume=%v matcher'sız=%v bekleniyordu:\n%s", resumeFound, plainFound, raw)
	}
}

// settings.json okunamıyorsa (dizin/izin) sessizce boş sayılmaz, ezilmez ve
// failed=true olur.
func TestInstallHooksReportsWriteFailure(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	// settings.json bir dizin: okuma/yazma başarısız.
	if err := os.MkdirAll(filepath.Join(home, ".claude", "settings.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	report, failed := installHooks(true)
	if !failed {
		t.Error("okuma hatası failed=true olmalı")
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "!") ||
		!strings.Contains(got, "okunamadi") || !strings.Contains(got, "KAYDEDILMEDI") {
		t.Errorf("okuma hatası raporlanmalı:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); err != nil {
		t.Errorf("settings.json dizini korunmalı: %v", err)
	}
}

// git çalıştırılabilir olmayan kancayı yalnız bir ipucuyla atlar ve commit
// geçer: kalite kapısı kurulduğu yerde gerçekten koşmalı, eski 0644 kurulum da
// ikinci koşumda onarılmalı.
func TestQualityGateIsExecutable(t *testing.T) {
	if isWindows() {
		t.Skip("Windows'ta çalıştırma biti yok")
	}
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	installQualityGate(mem, true)
	hook := filepath.Join(mem, ".githooks", "pre-commit")
	info, err := os.Stat(hook)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("kanca çalıştırılabilir olmalı: %v %v", info.Mode(), err)
	}
	if err := os.Chmod(hook, 0o644); err != nil {
		t.Fatal(err)
	}
	report, _ := installQualityGate(mem, true)
	if info, _ := os.Stat(hook); info.Mode().Perm()&0o100 == 0 || !strings.Contains(strings.Join(report, "\n"), "calistirilabilir") {
		t.Errorf("eski 0644 kurulum onarılmalı: %v\n%s", info.Mode(), strings.Join(report, "\n"))
	}
}

// Hook komutu sahipliği sıkıdır: yolun tam `.agent-context/bin/ctx` kuyruğu
// olmalı, komut tek ve bilinen bayraklarla sınırlı olmalı.
func TestOurHookCommandStrict(t *testing.T) {
	wrapper := ctxWrapper()
	good := []string{
		`"` + wrapper + `" hook index`,
		wrapper + ` hook index`,
		`"C:\Users\u\.agent-context\bin\ctx.bat" hook index --repo x`,
		`"C:\Users\u\.local\share\agent-memory\bin\ctx.exe" hook index`,
		`/home/u/.local/share/agent-memory/bin/ctx hook index`,
		`"` + wrapper + `" hook flush --tool claude --reason sessionend`,
		`"` + wrapper + `" hook index --transcript /tmp/t.jsonl`,
	}
	for _, cmd := range good {
		root := "index"
		if strings.Contains(cmd, "hook flush") {
			root = "flush"
		}
		if !ourHookCommand(cmd, root) {
			t.Errorf("gerçek ctx komutu kabul edilmeli: %q", cmd)
		}
	}
	bad := []string{
		`"/home/u/.local/share/agent-memory/bin/ctx.bat" hook index`,
		`"/home/u/.local/share/fake-agent-memory/bin/ctx" hook index`,
		`"/home/u/.local/share/agent-memory/ctx" hook index`,
		`"` + wrapper + `" hook index && mytool`,
		`"` + wrapper + `" hook index; mytool`,
		`"/tmp/fake.agent-context/bin/ctx" hook index`,
		`"` + wrapper + `" hook index --unknown x`,
		`"` + wrapper + `" hook index --tool`,
		`"` + wrapper + `" hook index extra`,
		`"` + wrapper + `" hook index ` + "`mytool`",
		`"` + wrapper + `" hook index` + "\nmytool",
		`mytool hook index`,
	}
	for _, cmd := range bad {
		if ourHookCommand(cmd, "index") {
			t.Errorf("yabancı/birleşik komut kabul edilmemeli: %q", cmd)
		}
	}
}

// Eski python script kaydı yalnız gerçekten python + ctx_index.py ise bizimdir.
func TestLegacyHookCommandStrict(t *testing.T) {
	good := []string{
		`python "/eski/ctx_index.py"`,
		`python3 /eski/ctx_index.py`,
		`py "ctx_index.py"`,
		`/usr/bin/python "C:\eski\ctx_index.py"`,
		`python3.12 /home/u/.agent-context/hooks/ctx_index.py`,
		`python "/home/u/.agent-context/hooks/ctx_index.py" --repo /x`,
		`python -u -W ignore /x/ctx_index.py --tool claude --reason sessionstart`,
	}
	for _, cmd := range good {
		if !legacyHookCommand(cmd, "ctx_index.py") {
			t.Errorf("eski ctx kaydı kabul edilmeli: %q", cmd)
		}
	}
	bad := []string{
		`mytool --config ctx_index.py`,
		`python mytool.py --config ctx_index.py`,
		`python "/eski/other.py"`,
		`sh -c "python /eski/ctx_index.py"`,
		`python "/eski/ctx_index.py" && mytool`,
		`python "/eski/ctx_index.py"; rm -rf /`,
		`mytool ctx_index.py`,
		`python /eski/ctx_index.py --config ctx_index.py`,
		`python /eski/ctx_index.py extra`,
		`python /eski/ctx_index.py --repo`,
		`python -W /eski/ctx_index.py`,
		`python -m yabanci /tmp/ctx_index.py`,
		`python3 -u -m yabanci /tmp/ctx_index.py`,
		`python -c "print(1)" /tmp/ctx_index.py`,
	}
	for _, cmd := range bad {
		if legacyHookCommand(cmd, "ctx_index.py") {
			t.Errorf("yabancı/ birleşik komut kabul edilmemeli: %q", cmd)
		}
	}
}

// Yabancı komutun içinde ctx_index.py geçmesi onu bizim legacy kaydımız yapmaz.
func TestBootstrapPreservesForeignLegacyMention(t *testing.T) {
	home, _ := bootstrapArea(t)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"hooks": {"SessionStart": [{"hooks": [{"type": "command", `+
			`"command": "mytool --config ctx_index.py"}]}]}}`)
	env, _, _ := testEnv()
	if code := Bootstrap(env, optsOf("deneme")); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	komutlar := settingsCommands(t, home)
	if !strings.Contains(komutlar, "mytool --config ctx_index.py") {
		t.Errorf("yabancı rakip komut korunmalı: %s", komutlar)
	}
	if strings.Count(komutlar, hookCommand("index")) != 1 {
		t.Errorf("ctx index kaydı bir kez eklenmeli: %s", komutlar)
	}
}

// Eski sürüm matcher'sız kancayı matcher'lı gruba koymuş olabilir: taşınır ve
// ikinci kez eklenmez; ikinci koşum dosyayı değiştirmez.
func TestMatcherGroupMigration(t *testing.T) {
	home, _ := bootstrapArea(t)
	eskiKayit := `{"hooks": {"SessionStart": [{"matcher": "resume", "hooks": [` +
		`{"type": "command", "command": ` + jsonString(hookCommand("index")) +
		`, "statusMessage": "benim", "timeout": 99}]}]}}`
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), eskiKayit)
	report, failed := installHooks(true)
	if failed {
		t.Fatalf("taşıma başarısız: %v", report)
	}
	raw := readFile(t, filepath.Join(home, ".claude", "settings.json"))
	var ayar struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command       string `json:"command"`
				StatusMessage string `json:"statusMessage"`
				Timeout       int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(raw), &ayar); err != nil {
		t.Fatalf("ayar JSON: %v\n%s", err, raw)
	}
	indexCount := 0
	plainFound := false
	for _, g := range ayar.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if h.Command == hookCommand("index") {
				indexCount++
				if g.Matcher != "" {
					t.Errorf("ctx index yanlış grupta kaldı (matcher=%q):\n%s", g.Matcher, raw)
				} else {
					plainFound = true
					if h.StatusMessage != "benim" || h.Timeout != 99 {
						t.Errorf("taşınan kaydın alanları korunmalı: %+v", h)
					}
				}
			}
		}
	}
	if indexCount != 1 || !plainFound {
		t.Errorf("matcher'sız grupta tek kayıt beklenir (count=%d):\n%s", indexCount, raw)
	}
	report2, failed2 := installHooks(true)
	if failed2 {
		t.Fatalf("ikinci koşum başarısız: %v", report2)
	}
	if got := readFile(t, filepath.Join(home, ".claude", "settings.json")); got != raw {
		t.Errorf("ikinci koşum dosyayı değiştirdi:\nönce:\n%s\nsonra:\n%s", raw, got)
	}
	joined := strings.Join(report2, "\n")
	if !strings.Contains(joined, "= settings.json[SessionStart]: index kayitli") {
		t.Errorf("ikinci koşum 'kayitli' demeli:\n%s", joined)
	}
	if strings.Contains(joined, "eklendi") || strings.Contains(joined, "↻") {
		t.Errorf("ikinci koşum değişiklik raporlamamalı:\n%s", joined)
	}
}

// settings.json'un beklenmedik biçimi bayt bayt korunur; hook kaydedilmez,
// uyarı verilir ve çıkış 1'dir.
func TestStrictSettingsShapePreserved(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"hooks-array", `{"hooks": []}`},
		{"event-not-array", `{"hooks": {"SessionStart": "x"}}`},
		{"event-bad-element", `{"hooks": {"SessionStart": [42]}}`},
		{"event-group-missing-hooks", `{"hooks": {"SessionStart": [{"matcher": "resume"}]}}`},
		{"event-group-null-hooks", `{"hooks": {"SessionStart": [{"hooks": null}]}}`},
		{"event-hooks-not-array", `{"hooks": {"SessionStart": [{"hooks": "x"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := bootstrapArea(t)
			path := filepath.Join(home, ".claude", "settings.json")
			writeFile(t, path, tc.body)
			env, out, _ := testEnv()
			if code := Bootstrap(env, optsOf("deneme")); code != 1 {
				t.Fatalf("exit = %d, beklenen 1:\n%s", code, out.String())
			}
			if got := readFile(t, path); got != tc.body {
				t.Errorf("settings.json değiştirildi:\n%s", got)
			}
			got := out.String()
			if !strings.Contains(got, "! settings.json (SessionStart bicimi beklenmedik) — hook KAYDEDILMEDI, elle ekleyin") {
				t.Errorf("uyarı beklenir:\n%s", got)
			}
		})
	}
}

// Kurulum hatası Bootstrap'ı 1 yapar; yabancı pre-commit'i korumak hata değildir.
func TestBootstrapInstallFailureExitCode(t *testing.T) {
	home, _ := bootstrapArea(t)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "settings.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	env, out, _ := testEnv()
	if code := Bootstrap(env, optsOf("deneme")); code != 1 {
		t.Errorf("settings.json yazılamazken exit = %d, beklenen 1:\n%s", code, out.String())
	}
}

// Okunamayan settings.json boş sayılıp yeniden yazılmaz: kullanıcı ayarları
// bayt bayt korunur, uyarı basılır ve çıkış 1 olur.
func TestBootstrapUnreadableSettingsNotOverwritten(t *testing.T) {
	if isWindows() {
		t.Skip("chmod 000 Windows'ta okunamaz kılmaz")
	}
	home, _ := bootstrapArea(t)
	path := filepath.Join(home, ".claude", "settings.json")
	original := `{"theme": "dark", "hooks": {"SessionStart": []}}`
	writeFile(t, path, original)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0o644)
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("root: chmod 000 dosyayı okunamaz kılmıyor")
	}
	env, out, _ := testEnv()
	if code := Bootstrap(env, optsOf("deneme")); code != 1 {
		t.Fatalf("exit = %d, beklenen 1:\n%s", code, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "! settings.json okunamadi") ||
		!strings.Contains(got, "hook KAYDEDILMEDI, elle ekleyin") {
		t.Errorf("okuma hatası uyarısı beklenir:\n%s", got)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != original {
		t.Errorf("settings.json bozuldu:\n%s", got)
	}
}

// kullanıcı kancası yalnız işaret satırını uzun bir yorumda anıyorsa bizim
// sayılmaz, ezilmez; gerçek işaret satırı ise güncellenir.
func TestQualityGateMarkerMustBeOwnLine(t *testing.T) {
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	hook := filepath.Join(mem, ".githooks", "pre-commit")
	yabanci := "#!/bin/sh\necho 'ctx-owned: pre-commit v1 degil'\n"
	writeFile(t, hook, yabanci)
	report, failed := installQualityGate(mem, true)
	if failed {
		t.Errorf("yabancı kancayı korumak hata değil: %v", report)
	}
	if got := readFile(t, hook); got != yabanci {
		t.Errorf("yabancı pre-commit ezildi:\n%s", got)
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "DOKUNULMADI") {
		t.Errorf("yabancı dosya raporlanmalı:\n%s", got)
	}

	markerli := "#!/bin/sh\n# ctx-owned: pre-commit v1\necho \"baska\"\n"
	writeFile(t, hook, markerli)
	report, failed = installQualityGate(mem, true)
	if failed {
		t.Errorf("işaretli dosya güncellenirken hata: %v", report)
	}
	want, _ := template("hooks/pre-commit")
	if got := normalizeNewlines(readFile(t, hook)); got != normalizeNewlines(want) {
		t.Errorf("işaretli ctx şablonu güncellenmedi:\n%s", got)
	}
}

// Aynı olayda hedef grupta bir, yanlış (matcher'lı) grupta ikinci ctx kaydı
// varsa ikisi de korunur; silinmez, uyarı verilir, failed olmaz.
func TestMatcherGroupDuplicatePreservedAndWarned(t *testing.T) {
	home, _ := bootstrapArea(t)
	hedef := `{"type":"command","command":` + jsonString(hookCommand("index")) +
		`,"statusMessage":"hedef"}`
	ikinci := `{"type":"command","command":` + jsonString(hookCommand("index")) +
		`,"statusMessage":"ikinci","timeout":99}`
	body := `{"hooks": {"SessionStart": [` +
		`{"hooks": [` + hedef + `]},` +
		`{"matcher": "resume", "hooks": [` + ikinci + `]}]}}`
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), body)
	report, failed := installHooks(true)
	if failed {
		t.Fatalf("çift kayıt uyarısı hata değil: %v", report)
	}
	joined := strings.Join(report, "\n")
	wantWarn := "! settings.json[SessionStart]: index matcher grubunda ikinci ctx kaydi var — elle temizleyin"
	if !strings.Contains(joined, wantWarn) {
		t.Errorf("çift kayıt uyarısı beklenir:\n%s", joined)
	}
	raw := readFile(t, filepath.Join(home, ".claude", "settings.json"))
	var ayar struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command       string `json:"command"`
				StatusMessage string `json:"statusMessage"`
				Timeout       int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(raw), &ayar); err != nil {
		t.Fatalf("ayar JSON: %v\n%s", err, raw)
	}
	indexCount := 0
	hedefFound, ikinciFound := false, false
	for _, g := range ayar.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if h.Command != hookCommand("index") {
				continue
			}
			indexCount++
			if h.StatusMessage == "hedef" {
				hedefFound = true
			}
			if h.StatusMessage == "ikinci" && h.Timeout == 99 && g.Matcher == "resume" {
				ikinciFound = true
			}
		}
	}
	if indexCount != 2 || !hedefFound || !ikinciFound {
		t.Errorf("iki kayıt da alanlarıyla korunmalı (count=%d hedef=%v ikinci=%v):\n%s",
			indexCount, hedefFound, ikinciFound, raw)
	}
}

// İki eski alt dizgeyi yorum/echo olarak anan kullanıcı betiği bizim eski
// şablonumuz değildir: dokunulmaz.
func TestQualityGatePreservesUserScriptMentioningLegacyStrings(t *testing.T) {
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	hook := filepath.Join(mem, ".githooks", "pre-commit")
	yabanci := "#!/bin/sh\n" +
		"# Hafiza deposu pre-commit — bilgi-kalitesi kapisi.\n" +
		"echo \"validate --full --memory $(git rev-parse --show-toplevel)\"\n"
	writeFile(t, hook, yabanci)
	report, failed := installQualityGate(mem, true)
	if failed {
		t.Errorf("yabancı betiği korumak hata değil: %v", report)
	}
	if got := readFile(t, hook); got != yabanci {
		t.Errorf("kullanıcı betiği ezildi:\n%s", got)
	}
	if got := strings.Join(report, "\n"); !strings.Contains(got, "DOKUNULMADI") {
		t.Errorf("yabancı betik raporlanmalı:\n%s", got)
	}
}

func TestBootstrapForeignQualityGateNotAFailure(t *testing.T) {
	_, proj := bootstrapArea(t)
	env, _, _ := testEnv()
	if code := Bootstrap(env, optsOf("deneme")); code != 0 {
		t.Fatalf("ilk kurulum exit = %d", code)
	}
	hook := filepath.Join(proj, ".memory", ".githooks", "pre-commit")
	yabanci := "#!/bin/sh\necho benim kancam\n"
	writeFile(t, hook, yabanci)
	env2, out2, _ := testEnv()
	if code := Bootstrap(env2, optsOf("deneme")); code != 0 {
		t.Errorf("yabancı pre-commit yüzünden exit = %d, beklenen 0:\n%s", code, out2.String())
	}
	if got := readFile(t, hook); got != yabanci {
		t.Errorf("yabancı pre-commit ezildi:\n%s", got)
	}
	if !strings.Contains(out2.String(), "DOKUNULMADI") {
		t.Errorf("yabancı dosya raporlanmalı:\n%s", out2.String())
	}
}
