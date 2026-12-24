package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Doğrulama motoru: `ctx validate`, `ctx doctor` ve pre-commit AYNI Check'i
// koşar — mantık iki kez yazılmaz, test de bir kez yazılır.

func validNote(title, extra string) string {
	return "---\ntitle: " + title + "\ndescription: D aciklama\n" + extra +
		"updated: 2026-08-13\n---\n\ngovde metni\n"
}

func validArea(t *testing.T) string {
	t.Helper()
	mem := t.TempDir()
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# devam\n")
	return mem
}

func findingsByPath(fs []Finding) map[string][]string {
	out := map[string][]string{}
	for _, f := range fs {
		out[f.Path] = append(out[f.Path], f.Level+": "+f.Msg)
	}
	return out
}

func TestCheckClean(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "a.md"), validNote("A", "status: active\n"))
	fs, err := Check(mem, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 0 {
		t.Errorf("temiz korpusta bulgu: %v", fs)
	}
}

func TestCheckStructure(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "fmsiz.md"), "frontmatter yok\n")
	writeFile(t, filepath.Join(mem, "facts", "eksik.md"),
		"---\ntitle: E\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "durum.md"),
		"---\ntitle: D\ndescription: x\nstatus: uydurma\nupdated: 2026-08-13\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "eski-eksen.md"),
		"---\ntitle: L\ndescription: x\nlifecycle: current\nupdated: 2026-08-13\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "kotueksen.md"),
		"---\ntitle: K\ndescription: x\nlifecycle: uydurma\nupdated: 2026-08-13\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "t1.md"), validNote("Ayni", ""))
	writeFile(t, filepath.Join(mem, "facts", "t2.md"), validNote("Ayni", ""))

	fs, err := Check(mem, false)
	if err != nil {
		t.Fatal(err)
	}
	byPath := findingsByPath(fs)
	check := func(path, substr string) {
		t.Helper()
		for _, m := range byPath[path] {
			if strings.Contains(m, substr) {
				return
			}
		}
		t.Errorf("%s: %q yok %v", path, substr, byPath[path])
	}
	check("facts/fmsiz.md", "frontmatter")
	check("facts/eksik.md", "description")
	check("facts/durum.md", "gecersiz status")
	check("facts/eski-eksen.md", "eskidi")
	check("facts/kotueksen.md", "gecersiz lifecycle")
	if n := len(byPath["facts/t2.md"]); n == 0 {
		t.Errorf("başlık tekrarı uyarılmalı")
	}
}

func TestCheckLinks(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "a.md"),
		"---\ntitle: A\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\n"+
			"[kirik](yok.md) ve [[olmayan-not]] ve [saglam](b.md)\n")
	writeFile(t, filepath.Join(mem, "facts", "b.md"), validNote("B", ""))

	fs, _ := Check(mem, false)
	byPath := findingsByPath(fs)
	found := func(substr string) bool {
		for _, m := range byPath["facts/a.md"] {
			if strings.Contains(m, substr) {
				return true
			}
		}
		return false
	}
	if !found("kirik markdown link") {
		t.Errorf("kırık link yakalanmalı: %v", byPath["facts/a.md"])
	}
	if !found("cozumlenmeyen wiki-link") {
		t.Errorf("çözülemeyen wiki-link uyarılmalı: %v", byPath["facts/a.md"])
	}
}

func TestCheckReviewDueOnlyActive(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "eski.md"),
		"---\ntitle: E\ndescription: x\nstatus: active\nupdated: 2020-01-01\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "arsiv.md"),
		"---\ntitle: R\ndescription: x\nstatus: archived\nupdated: 2020-01-01\n---\n\ngovde\n")

	fs, _ := Check(mem, false)
	byPath := findingsByPath(fs)
	has := func(path, substr string) bool {
		for _, m := range byPath[path] {
			if strings.Contains(m, substr) {
				return true
			}
		}
		return false
	}
	if !has("facts/eski.md", "review-due") {
		t.Errorf("aktif eski not review-due almalı: %v", byPath)
	}
	if has("facts/arsiv.md", "review-due") {
		t.Errorf("arşiv not tazelik sormamalı: %v", byPath["facts/arsiv.md"])
	}
}

func TestCheckFullSweep(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "temiz.md"), validNote("T", ""))
	fs, _ := Check(mem, false)
	for _, f := range fs {
		if strings.Contains(f.Msg, "PII") || strings.Contains(f.Msg, "gizli") {
			t.Fatalf("hızlı modda PII bakılmamalı: %v", f)
		}
	}
	writeFile(t, filepath.Join(mem, "facts", "sızıntı.md"),
		"---\ntitle: S\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\n"+
			"iletisim ornek@example.com ve api_key: ABCDEF1234567890abcdef\n")
	full, _ := Check(mem, true)
	msgs := []string{}
	for _, f := range full {
		msgs = append(msgs, f.Msg)
	}
	joined := strings.Join(msgs, "\n")
	if !strings.Contains(joined, "e-posta") {
		t.Errorf("e-posta yakalanmalı: %v", msgs)
	}
	if !strings.Contains(joined, "gizli anahtar") {
		t.Errorf("atanmış secret yakalanmalı: %v", msgs)
	}
}

// Durum dosyaları (tasks/, sessions/) not değil ama her oturum serbest metin
// alır: --full taraması onları da kapsar; ham dökümler (.pending) kapsamaz.
func TestCheckFullSweepsStateFiles(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n\n- musteri ornek@example.com aranacak\n")
	writeFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"), `{"reason":"token=ABCDEF1234567890abcdef"}`+"\n")
	writeFile(t, filepath.Join(mem, "sessions", ".pending", "claude-1.md"), "ham ornek@example.com\n")
	if fs, _ := Check(mem, false); containsMsg(fs, "PII") {
		t.Fatalf("hızlı modda durum dosyası taranmamalı: %v", fs)
	}
	byPath := findingsByPath(mustCheck(t, mem, true))
	if !strings.Contains(strings.Join(byPath["tasks/OPEN.md"], "\n"), "e-posta") {
		t.Errorf("OPEN.md'deki e-posta yakalanmalı: %v", byPath)
	}
	if !strings.Contains(strings.Join(byPath["sessions/capture-log.jsonl"], "\n"), "gizli anahtar") {
		t.Errorf("capture-log'daki secret yakalanmalı: %v", byPath)
	}
	if len(byPath["sessions/.pending/claude-1.md"]) != 0 {
		t.Errorf("ham döküm taranmamalı: %v", byPath)
	}
}

func mustCheck(t *testing.T, mem string, full bool) []Finding {
	t.Helper()
	fs, err := Check(mem, full)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestCheckTaskState(t *testing.T) {
	// OPEN yok → indeks hatası.
	bare := validArea(t)
	writeFile(t, filepath.Join(bare, "tasks", "is.md"),
		"---\ntitle: Is\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\nyapilacak\n")
	if fs, _ := Check(bare, false); !containsMsg(fs, "listelenmiyor") {
		t.Errorf("indekssiz aktif task yakalanmalı: %v", fs)
	}

	root := validArea(t)
	writeFile(t, filepath.Join(root, "tasks", "is.md"),
		"---\ntitle: Is\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\n- [x] bitti sayma\n")
	writeFile(t, filepath.Join(root, "tasks", "hayalet.md"),
		"---\ntitle: H\ndescription: x\nstatus: archived\nupdated: 2026-08-13\n---\n\nkapandi\n")
	writeFile(t, filepath.Join(root, "tasks", "OPEN.md"),
		"# acik\n- [Is](is.md)\n- [H](hayalet.md)\n")

	fs, _ := Check(root, false)
	byPath := findingsByPath(fs)
	closed := false
	for path, msgs := range byPath {
		for _, m := range msgs {
			if strings.HasPrefix(path, "tasks/is.md:") && strings.Contains(m, "kapanmis madde") {
				closed = true
			}
		}
	}
	if !closed {
		t.Errorf("işaretli madde yakalanmalı: %v", byPath)
	}
	has := func(path, substr string) bool {
		for _, m := range byPath[path] {
			if strings.Contains(m, substr) {
				return true
			}
		}
		return false
	}
	if !has("tasks/hayalet.md", "listeleniyor") {
		t.Errorf("arşiv task indekste kalmamalı: %v", byPath)
	}
}

func TestOpenIndexCarriesOnlyOpenWork(t *testing.T) {
	root := validArea(t)
	writeFile(t, filepath.Join(root, "ctx.yaml"), "closed_markers: [KAPANDI, pushlu]\nopen_row_max_chars: 40\n")
	writeFile(t, filepath.Join(root, "tasks", "is.md"),
		"---\ntitle: Is\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\nyapilacak\n")
	writeFile(t, filepath.Join(root, "tasks", "OPEN.md"), strings.Join([]string{
		"# acik",
		"| Dosya | Durum |",
		"|---|---|",
		"| [Is](is.md) | A pushlu (abc123) · kalan: canli gozlem |",
		"| [Is](is.md) | kalan: canli gozlem, ardindan urun sahibinin karari, sonra olcum |",
		"Kapanan satir SILINIR; `KAPANDI` yazilmaz. ctx:acik",
		"",
	}, "\n"))

	fs, _ := Check(root, false)
	byPath := findingsByPath(fs)
	has := func(path, substr string) bool {
		for _, m := range byPath[path] {
			if strings.Contains(m, substr) {
				return true
			}
		}
		return false
	}
	if !has("tasks/OPEN.md:4", "kapanan isi") {
		t.Errorf("indeksteki kapanis beyani yakalanmali: %v", byPath)
	}
	if !has("tasks/OPEN.md:5", "karakter") {
		t.Errorf("uzun indeks hucresi yakalanmali: %v", byPath)
	}
	if len(byPath["tasks/OPEN.md:6"]) != 0 {
		t.Errorf("ctx:acik satiri muaf olmali: %v", byPath["tasks/OPEN.md:6"])
	}

	// Sinir ayarlanmamissa uzunluk denetimi kapali.
	writeFile(t, filepath.Join(root, "ctx.yaml"), "closed_markers: [KAPANDI]\n")
	fs, _ = Check(root, false)
	if containsMsg(fs, "karakter") {
		t.Errorf("open_row_max_chars yokken uzunluk denetimi calismamali: %v", fs)
	}
}

func containsMsg(fs []Finding, substr string) bool {
	for _, f := range fs {
		if strings.Contains(f.Msg, substr) {
			return true
		}
	}
	return false
}

// JSON anahtari tirnakli oldugunda da atanmis siri yakalanmali; anahtar
// gectigi ama deger atanmadigi metin yakalanmamali.
func TestCheckSecretJSONKey(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "json-poz.md"),
		validNote("JP", "")+`{"token": "abcdef1234567890XYZ"}`+"\n")
	writeFile(t, filepath.Join(mem, "facts", "json-neg.md"),
		validNote("JN", "")+`"token" degeri disarida`+"\n")
	byPath := findingsByPath(mustCheck(t, mem, true))
	if !strings.Contains(strings.Join(byPath["facts/json-poz.md"], "\n"), "gizli anahtar") {
		t.Errorf("JSON tirnakli token yakalanmali: %v", byPath["facts/json-poz.md"])
	}
	if strings.Contains(strings.Join(byPath["facts/json-neg.md"], "\n"), "gizli anahtar") {
		t.Errorf("deger atanmayan anahtar yakalanmamali: %v", byPath["facts/json-neg.md"])
	}
}

func TestCheckReportsUnknownPIIProfile(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "pii_profiles: [typo]\n")
	writeFile(t, filepath.Join(mem, "facts", "a.md"),
		validNote("A", "")+"iletisim ornek@example.com\n")
	fs := mustCheck(t, mem, true)
	found := false
	for _, f := range fs {
		if f.Path == "ctx.yaml" && f.Level == "hata" &&
			strings.Contains(f.Msg, "bilinmeyen pii_profiles: typo (gecerli: de, tr, us)") {
			found = true
		}
	}
	if !found {
		t.Errorf("Check bilinmeyen profili ctx.yaml hatasi olarak bildirmeli: %v", fs)
	}
	if !containsMsg(fs, "e-posta") {
		t.Errorf("bilinmeyen profilde de evrensel tarama kosmali: %v", fs)
	}
}

func TestValidateRejectsUnknownPIIProfile(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "pii_profiles: [typo]\n")
	env, out, _ := testEnv()
	if code := Validate(env, ValidateOptions{Memory: mem, Full: true}); code != 2 {
		t.Fatalf("bilinmeyen profil exit 2 olmali, got %d: %s", code, out.String())
	}
	want := "HATA: bilinmeyen pii_profiles: typo (gecerli: de, tr, us)"
	if !strings.Contains(out.String(), want) {
		t.Errorf("beklenen hata satiri yok:\n%s", out.String())
	}
	if strings.Contains(out.String(), "profil(typo)") {
		t.Errorf("bilinmeyen profil etkin gibi gorunmemeli:\n%s", out.String())
	}
}

func TestValidateListsOnlyActivePIIProfiles(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "pii_profiles: [TR, tr]\n")
	env, out, _ := testEnv()
	if code := Validate(env, ValidateOptions{Memory: mem, Full: true}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "profil(tr)") {
		t.Errorf("etkin profil listelenmeli:\n%s", out.String())
	}
}

func TestPIIMatchDigitEdgesPreserved(t *testing.T) {
	card := universalPII[2]
	if !card.match("kart 4111 1111 1111 1111 son") {
		t.Error("bosluklu gecerli kart yakalanmali")
	}
	if !card.match("4111111111111111") {
		t.Error("gecerli kart yakalanmali")
	}
	if card.match("14111111111111111") || card.match("41111111111111111") {
		t.Error("rakama komsu kart reddedilmeli")
	}
}

func TestPIIMatchFastOnLongDigitRun(t *testing.T) {
	digits := strings.Repeat("1", 100_000)
	start := time.Now()
	if universalPII[2].match(digits) {
		t.Fatal("bitisik rakam kosusu kart olmamali")
	}
	if !testing.Short() && time.Since(start) > time.Second {
		t.Fatalf("pii match karesel yavas: %v", time.Since(start))
	}
}

func TestCheckFullSweepsUppercaseStateFiles(t *testing.T) {
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "tasks", "A.MD"), "iletisim ornek@example.com\n")
	writeFile(t, filepath.Join(mem, "sessions", "S.JSONL"), `{"token": "ABCDEF1234567890abcdef"}`+"\n")
	byPath := findingsByPath(mustCheck(t, mem, true))
	if !strings.Contains(strings.Join(byPath["tasks/A.MD"], "\n"), "e-posta") {
		t.Errorf("buyuk harfli uzantili gorev dosyasi taranmali: %v", byPath)
	}
	if !strings.Contains(strings.Join(byPath["sessions/S.JSONL"], "\n"), "gizli anahtar") {
		t.Errorf("buyuk harfli uzantili oturum dosyasi taranmali: %v", byPath)
	}
}

func TestValidateReport(t *testing.T) {
	env, out, _ := testEnv()
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "facts", "a.md"), validNote("A", ""))
	if code := Validate(env, ValidateOptions{Memory: mem}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "bulgu yok") {
		t.Errorf("çıktı %q", out.String())
	}
	env2, out2, _ := testEnv()
	if code := Validate(env2, ValidateOptions{Memory: mem, Full: true}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out2.String(), "PII kapsami") {
		t.Errorf("tam mod kapsamı yazmalı: %q", out2.String())
	}
}
