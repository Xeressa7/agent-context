package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// Kimlik paketi: kullanıcının konu olduğu yerde (proje dışı oturum, devam
// sorusu) bütçeyle gelir; proje oturumu ondan bedel ödemez. Kurallar paketin
// parçası değildir: ~/.claude/CLAUDE.md importuyla her oturumda ve alt ajanda.

func profileHome(t *testing.T) (home, mem string) {
	t.Helper()
	home, mem = globalHome(t)
	old := profileNow
	profileNow = func() time.Time { return time.Date(2026, 11, 25, 14, 30, 0, 0, time.FixedZone("TRT", 3*3600)) }
	t.Cleanup(func() { profileNow = old })
	writeFile(t, filepath.Join(mem, "profil", "Kimlik.md"),
		"# Kimlik\n\n<!-- yonerge -->\n\n- Hitap: Onur\n- Is: yapi denetim yazilimi\n")
	writeFile(t, filepath.Join(mem, "profil", "Kurallar.md"),
		"# Kurallar\n\n- Talimatsiz commit yok — kullanici karar verir.\n")
	writeFile(t, filepath.Join(mem, "profil", "Son-Oturum.md"),
		"# Son oturum\n\n## 2026-11-25 12:00 · tarayici · abcd1234\n\nHP tarayici eSCL'e alindi.\n\n"+
			"## 2026-11-24 09:00 · rdp · ffff0000\n\nIKINCI KART\n\n"+
			"## 2026-11-23 09:00 · eski · eeee0000\n\nUCUNCU KART\n")
	writeFile(t, filepath.Join(mem, "profil", "Konular.md"),
		"# Konular\n\n### Genel katman\n**Durum:** Faz 2\nuzun ayrinti satiri\n**Sonraki adım:** kimlik testleri\n")
	return home, mem
}

func TestProfileBlockShapes(t *testing.T) {
	profileHome(t)
	g, _ := store.GlobalContext()
	block := ProfileBlock(g, "abcd1234ef", profileBudget, false)
	for _, want := range []string{
		"KIMLIK PAKETI", "oturum=abcd1234;", "simdi=2026-11-25 14:30 +03:00",
		"Hitap: Onur", "HP tarayici eSCL'e alindi", "IKINCI KART",
		"### Genel katman", "**Durum:** Faz 2", "**Sonraki adım:** kimlik testleri", "ctx rule",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("blok %q içermeli:\n%s", want, block)
		}
	}
	// Kurallar CLAUDE.md'den gelir; burada ikinci kez ödenmez.
	for _, not := range []string{"yonerge", "UCUNCU KART", "uzun ayrinti", "Talimatsiz commit"} {
		if strings.Contains(block, not) {
			t.Errorf("blok %q içermemeli:\n%s", not, block)
		}
	}
}

func TestProfileBudgetFloorsAndMarker(t *testing.T) {
	_, mem := profileHome(t)
	var topics strings.Builder
	topics.WriteString("# Konular\n\n")
	for i := 0; i < 200; i++ {
		topics.WriteString("### Konu " + itoa(i) + " dolgu dolgu dolgu\n**Durum:** surer dolgu metni\n")
	}
	writeFile(t, filepath.Join(mem, "profil", "Konular.md"), topics.String())
	g, _ := store.GlobalContext()
	block := ProfileBlock(g, "", 2000, false)
	if n := len([]rune(block)); n > 2000+700 { // başlık + not satırı bütçe dışı
		t.Errorf("blok bütçeyi aşmamalı: %d", n)
	}
	if !strings.Contains(block, "kirpildi") || !strings.Contains(block, "~/.memory/profil/Konular.md") {
		t.Errorf("kırpma açıkça işaretlenmeli, kaynak gösterilmeli:\n%s", block)
	}
	if !strings.Contains(block, "Hitap: Onur") || !strings.Contains(block, "HP tarayici") {
		t.Errorf("asgari paylar diğer dosyaları korumalı:\n%s", block)
	}
}

func TestAllocateFitsAndRedistributes(t *testing.T) {
	if got := allocate([]int{10, 20, 30}, 1000); got[2] != 30 {
		t.Errorf("sığınca hepsi tam: %v", got)
	}
	got := allocate([]int{50, 100, 5000}, 1000)
	sum := 0
	for _, a := range got {
		sum += a
	}
	if sum != 1000 || got[0] != 50 || got[1] != 100 {
		t.Errorf("küçükler tam, artan büyüğe: %v (toplam %d)", got, sum)
	}
}

func TestProfileEmptyOnboardsOnlyWhenAsked(t *testing.T) {
	globalHome(t)
	g, _ := store.GlobalContext()
	if b := ProfileBlock(g, "", profileBudget, false); b != "" {
		t.Errorf("boş paket sessiz olmalı: %q", b)
	}
	if b := ProfileBlock(g, "", profileBudget, true); !strings.Contains(b, "en cok 3 kisa soru") {
		t.Errorf("tanışma talimatı beklenir: %q", b)
	}
}

func TestHookIndexIdentityOnlyOutsideProjects(t *testing.T) {
	home, _ := profileHome(t)
	proj := globalProject(t, home, "")

	env, out, _ := testEnv()
	HookIndex(env, home)
	outside := hookContext(t, out.String())
	if !strings.HasPrefix(outside, "KIMLIK PAKETI") || !strings.Contains(outside, "KISISEL HAFIZA HARITASI") {
		t.Errorf("proje dışında kimlik paketi önce gelmeli:\n%s", outside)
	}

	env, out, _ = testEnv()
	HookIndex(env, proj)
	inside := hookContext(t, out.String())
	for _, not := range []string{"KIMLIK PAKETI", "Hitap: Onur", "HP tarayici", "Talimatsiz commit"} {
		if strings.Contains(inside, not) {
			t.Errorf("proje oturumu %q için bedel ödememeli:\n%s", not, inside)
		}
	}
	for _, want := range []string{"ctx recap", "ctx rule", "ctx close --note ~/.memory/"} {
		if !strings.Contains(inside, want) {
			t.Errorf("referans satırı %q söylemeli:\n%s", want, inside)
		}
	}
}

func TestHookPromptRecapOncePerSession(t *testing.T) {
	home, _ := profileHome(t)
	proj := globalProject(t, home, "")
	writeFile(t, filepath.Join(proj, ".memory", "sessions", "CURRENT.md"), "# Nerede kaldik\n\nHAKEDIS EKRANI YARIM\n")
	prompt := func(session, text string) string {
		env, out, _ := testEnv()
		env.In = strings.NewReader(`{"session_id":"` + session + `","cwd":"` + filepath.ToSlash(proj) +
			`","prompt":` + jsonString(text) + `}`)
		HookPrompt(env, "")
		return out.String()
	}
	t.Cleanup(func() { resetSessionMarkers("s1"); resetSessionMarkers("s2") })
	got := prompt("s1", "Nerede kalmıştık?")
	if !strings.Contains(got, "HAKEDIS EKRANI YARIM") || !strings.Contains(got, "Hitap: Onur") {
		t.Fatalf("devam sorusu proje durumu + kimlik getirmeli:\n%s", got)
	}
	if strings.Index(got, "HAKEDIS") > strings.Index(got, "Hitap") {
		t.Errorf("proje içinde önce projenin durumu gelmeli:\n%s", got)
	}
	if again := prompt("s1", "nerede kalmistik"); strings.TrimSpace(again) != "" {
		t.Errorf("aynı oturumda ikinci kez ödenmemeli:\n%s", again)
	}
	if got := prompt("s2", "dün ne yaptık"); !strings.Contains(got, "KIMLIK PAKETI") {
		t.Errorf("'dün ne yaptık' devam sorusudur:\n%s", got)
	}
	for i, sessiz := range []string{"hakedis hesabini duzelt", "tamam devam",
		"geçen sefer yazdığın fonksiyonu sil", "<task-notification>nerede kaldik</task-notification>"} {
		if got := prompt("s3-"+itoa(i), sessiz); strings.TrimSpace(got) != "" {
			t.Errorf("%q sessiz kalmalı:\n%s", sessiz, got)
		}
	}
}

func TestPrivateNoteOutOfAutomaticContext(t *testing.T) {
	home, mem := globalHome(t)
	writeFile(t, filepath.Join(mem, "facts", "saglik.md"),
		"---\ntitle: Saglik\ndescription: ozel saglik notu\nvisibility: private\nstatus: active\nupdated: 2026-08-13\n---\n\n"+
			"`~/.config/ozel.conf` dosyasi.\n")
	env, out, _ := testEnv()
	HookIndex(env, home)
	if ctx := hookContext(t, out.String()); strings.Contains(ctx, "saglik") {
		t.Errorf("özel not haritaya girmemeli:\n%s", ctx)
	}
	g, _ := store.GlobalContext()
	if hits, _ := RecallForFile(g, filepath.Join(home, ".config", "ozel.conf")); len(hits) != 0 {
		t.Errorf("özel not hatırlatmayla gelmemeli: %v", hits)
	}
	env, out, _ = testEnv()
	Search(env, SearchOptions{Query: "saglik", Repo: home, Top: 8})
	if !strings.Contains(out.String(), "saglik.md") {
		t.Errorf("açık arama özel notu bulmalı:\n%s", out.String())
	}
}

func TestBootstrapGlobalScaffoldsIdentityAndRulesImport(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	t.Setenv("CODEX_HOME", "")
	// Kullanıcının kendi ~/.claude/CLAUDE.md içeriği korunur.
	writeFile(t, filepath.Join(home, ".claude", "CLAUDE.md"), "# Benim notlarim\n\nkendi satirim\n")
	chdir(t, home)
	mem := filepath.Join(home, ".memory")
	writeFile(t, filepath.Join(mem, "profil", "Kimlik.md"), "# Kimlik\n\n- Hitap: Onur\n")
	env, out, _ := testEnv()
	if code := BootstrapGlobal(env, GlobalBootstrapOptions{}); code != 0 {
		t.Fatalf("exit = %d:\n%s", code, out.String())
	}
	if got := readFile(t, filepath.Join(mem, "profil", "Kimlik.md")); !strings.Contains(got, "Onur") {
		t.Errorf("var olan Kimlik.md ezildi:\n%s", got)
	}
	for _, f := range []string{"Kurallar.md", "Son-Oturum.md", "Konular.md"} {
		if _, err := os.Stat(filepath.Join(mem, "profil", f)); err != nil {
			t.Errorf("%s kurulmalı", f)
		}
	}
	claude := readFile(t, filepath.Join(home, ".claude", "CLAUDE.md"))
	if !strings.Contains(claude, "kendi satirim") || !strings.Contains(claude, "\n@~/.memory/profil/Kurallar.md\n") {
		t.Errorf("CLAUDE.md kullanıcı içeriğini korumalı ve kuralları import etmeli:\n%s", claude)
	}
	if cfg := readFile(t, filepath.Join(mem, "ctx.yaml")); !strings.Contains(cfg, "skip_dirs: [profil]") {
		t.Errorf("profil not sayılmamalı (skip_dirs):\n%s", cfg)
	}
	env, _, _ = testEnv()
	BootstrapGlobal(env, GlobalBootstrapOptions{})
	if n := strings.Count(readFile(t, filepath.Join(home, ".claude", "CLAUDE.md")), rulesStart); n != 1 {
		t.Errorf("ikinci koşum bloğu çoğaltmamalı: %d", n)
	}
	if strings.Count(readFile(t, filepath.Join(mem, "ctx.yaml")), "skip_dirs") != 1 {
		t.Errorf("ikinci koşum skip_dirs'ü tekrar eklememeli")
	}
	if fs, _ := Check(mem, false); containsMsg(fs, "frontmatter") {
		t.Errorf("profil/ not sayılmamalı: %v", fs)
	}
	if raw := readFile(t, filepath.Join(home, ".claude", "settings.json")); !strings.Contains(raw, "hook prompt") {
		t.Error("devam sorusu kancası kurulmalı")
	}
}

func TestRuleAppendsOnceAndRefreshesCodex(t *testing.T) {
	home, mem := profileHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	writeFile(t, filepath.Join(home, ".codex", "AGENTS.md"), "# codex\n")
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "Önce planı göster — kullanıcı yönü belirler"}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	rules := readFile(t, filepath.Join(mem, "profil", "Kurallar.md"))
	if strings.Count(rules, "- Önce planı göster") != 1 {
		t.Errorf("kural eklenmeli:\n%s", rules)
	}
	env, _, _ = testEnv()
	Rule(env, RuleOptions{Text: "Önce planı göster — kullanıcı yönü belirler"})
	if strings.Count(readFile(t, filepath.Join(mem, "profil", "Kurallar.md")), "Önce planı") != 1 {
		t.Errorf("aynı kural iki kez eklenmemeli")
	}
	if codex := readFile(t, filepath.Join(home, ".codex", "AGENTS.md")); !strings.Contains(codex, "Önce planı göster") ||
		!strings.Contains(codex, "Talimatsiz commit") {
		t.Errorf("Codex kopyası tazelenmeli (import yok):\n%s", codex)
	}
}

func TestRuleRejectsManagementMarkers(t *testing.T) {
	home, mem := profileHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	rules := filepath.Join(mem, "profil", "Kurallar.md")
	before := readFile(t, rules)
	for _, text := range []string{
		"<!-- yorum -->",
		"a " + rulesStart + " b",
		"x --> y",
		"<!--",
	} {
		env, out, _ := testEnv()
		if code := Rule(env, RuleOptions{Text: text}); code != 2 {
			t.Errorf("%q: exit = %d, 2 olmali: %s", text, code, out.String())
		}
		if !strings.Contains(out.String(), "yonetim isareti iceremez") {
			t.Errorf("%q: hata mesaji: %q", text, out.String())
		}
		if got := readFile(t, rules); got != before {
			t.Errorf("%q: kural dosyasi degismemeli:\\n%s", text, got)
		}
	}
}

func TestRuleDuplicateRefreshesCodex(t *testing.T) {
	home, _ := profileHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	codex := filepath.Join(home, ".codex", "AGENTS.md")
	writeFile(t, codex, "# codex\n")
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "Talimatsiz commit yok — kullanici karar verir."}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if got := readFile(t, codex); !strings.Contains(got, "Talimatsiz commit yok") {
		t.Errorf("kural zaten var olsa da Codex kopyasi tazelenmeli:\\n%s", got)
	}
}

func TestUpsertBlockFindsEndAfterStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	old := "erken " + rulesEnd + "\n" + rulesStart + "\nonce\n" + rulesEnd + "\nson\n"
	writeFile(t, path, old)
	block := rulesStart + "\nyeni\n" + rulesEnd
	status, err := upsertBlock(path, block, true)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if status != "~" {
		t.Errorf("status = %q, ~ olmali", status)
	}
	want := "erken " + rulesEnd + "\n" + block + "\nson\n"
	if got := readFile(t, path); got != want {
		t.Errorf("sadece start sonrasi blok degismeli:\\ngot:\\n%s\\nwant:\\n%s", got, want)
	}
}

func TestUpsertBlockMissingEndIsSafe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	old := "once\n" + rulesStart + "\nbozuk\n"
	writeFile(t, path, old)
	block := rulesStart + "\nyeni\n" + rulesEnd
	if _, err := upsertBlock(path, block, true); err == nil {
		t.Error("kapanis isareti yoksa hata beklenir")
	}
	if got := readFile(t, path); got != old {
		t.Errorf("bozuk dosya degistirilmemeli:\\n%s", got)
	}
}

func TestUpsertBlockRejectsNestedAndDuplicateMarkers(t *testing.T) {
	for _, tc := range []struct{ name, old string }{
		{"ic ice", "once\n" + rulesStart + "\nkullanici\n" + rulesStart + "\nic\n" + rulesEnd + "\nson\n"},
		{"iki blok", rulesStart + "\na\n" + rulesEnd + "\nara\n" + rulesStart + "\nb\n" + rulesEnd + "\n"},
		{"artik kapanis", rulesStart + "\na\n" + rulesEnd + "\n" + rulesEnd + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "AGENTS.md")
			writeFile(t, path, tc.old)
			block := rulesStart + "\nyeni\n" + rulesEnd
			if _, err := upsertBlock(path, block, true); err == nil {
				t.Error("bozuk isaretli dosya hata dondurmeli")
			}
			if got := readFile(t, path); got != tc.old {
				t.Errorf("dosya bayt bayt korunmali:\ngot:\n%s\nwant:\n%s", got, tc.old)
			}
		})
	}
}

func TestRuleNestedMarkersExit2(t *testing.T) {
	home, _ := profileHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	codex := filepath.Join(home, ".codex", "AGENTS.md")
	before := rulesStart + "\na\n" + rulesStart + "\nb\n" + rulesEnd + "\n"
	writeFile(t, codex, before)
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "ic ice isaretli kural"}); code != 2 {
		t.Fatalf("ic ice isaretli dosyada exit 2 olmali, got %d: %s", code, out.String())
	}
	if got := readFile(t, codex); got != before {
		t.Errorf("bozuk codex dosyasi degismemeli:\n%s", got)
	}
	if !strings.Contains(out.String(), "!") {
		t.Errorf("uyari satiri basilmali: %q", out.String())
	}
}

// Codex AGENTS.md işaretleri bozuksa kaynak Kurallar.md hiç yazılmamalı:
// komut çıkış 2 dönerken kaynağa eklenmiş kural kısmi başarı olurdu.
func TestRuleCodexMarkupErrorLeavesSourceUntouched(t *testing.T) {
	home, mem := profileHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	codex := filepath.Join(home, ".codex", "AGENTS.md")
	writeFile(t, codex, rulesStart+"\na\n"+rulesStart+"\nb\n"+rulesEnd+"\n")
	rules := filepath.Join(mem, "profil", "Kurallar.md")
	before := readFile(t, rules)
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "yeni kural kaynaga yazilmamali"}); code != 2 {
		t.Fatalf("ic ice isaretli codex dosyasinda exit 2 olmali, got %d: %s", code, out.String())
	}
	if got := readFile(t, rules); got != before {
		t.Errorf("kaynak Kurallar.md degismemeli:\ngot:\n%s\nwant:\n%s", got, before)
	}
}

func TestRuleCodexStatErrorWarns(t *testing.T) {
	if isWindows() {
		t.Skip("symlink loop POSIX")
	}
	home, mem := profileHome(t)
	loop := filepath.Join(home, "codex-loop")
	if err := os.Symlink("codex-loop", loop); err != nil {
		t.Skipf("symlink: %v", err)
	}
	t.Setenv("CODEX_HOME", loop)
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "stat hata kurali"}); code != 0 && code != 1 {
		t.Fatalf("stat hatasi exit 0/1 olmali, got %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "!") || !strings.Contains(out.String(), "AGENTS.md") {
		t.Errorf("erisilemeyen codex yolu uyarilmali: %q", out.String())
	}
	report := strings.Join(installRules(mem, false), "\n")
	if !strings.Contains(report, "!") || !strings.Contains(report, "AGENTS.md") {
		t.Errorf("installRules erisilemeyen codex yolunu raporlamali: %q", report)
	}
}

func TestRuleCodexCopyErrorWarns(t *testing.T) {
	home, mem := profileHome(t)
	codexHome := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", codexHome)
	if err := os.MkdirAll(filepath.Join(codexHome, "AGENTS.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	env, out, _ := testEnv()
	if code := Rule(env, RuleOptions{Text: "yeni kural denemesi"}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "!") || !strings.Contains(out.String(), "codex") {
		t.Errorf("codex kopya hatasi uyarisi basilmali: %q", out.String())
	}
	if got := readFile(t, filepath.Join(mem, "profil", "Kurallar.md")); !strings.Contains(got, "yeni kural denemesi") {
		t.Errorf("kaynak kural eklenmeli:\\n%s", got)
	}

	report := strings.Join(installRules(mem, false), "\n")
	if !strings.Contains(report, "!") || !strings.Contains(report, "AGENTS.md") {
		t.Errorf("installRules codex hatasini raporlamali: %q", report)
	}
}

func TestHandoffCardWrittenMechanically(t *testing.T) {
	home, mem := profileHome(t)
	proj := globalProject(t, home, "")
	flush := func(session string, prompts ...string) {
		tr := filepath.Join(t.TempDir(), session+".jsonl")
		var recs []string
		for _, p := range prompts {
			recs = append(recs, `{"type": "user", "message": {"content": `+jsonString(p)+`}}`,
				`{"type": "assistant", "message": {"content": [{"type": "text", "text": "tamam"}]}}`)
		}
		writeJSONL(t, tr, recs)
		env, _, _ := testEnv()
		env.In = strings.NewReader(`{"transcript_path":"` + filepath.ToSlash(tr) + `","session_id":"` + session +
			`","cwd":"` + filepath.ToSlash(proj) + `"}`)
		HookFlush(env, FlushOptions{Repo: proj, Tool: "claude", Reason: "sessionend",
			Now: time.Date(2026, 11, 26, 9, 15, 0, 0, time.Local)})
	}
	flush("yeni1234aaaa", "<command-name>/clear</command-name>", "hakedis ekranini bitir", "testleri kos")
	cards := splitCards(profileText(mem, "Son-Oturum.md"))
	if len(cards) != 4 || !strings.HasPrefix(cards[0], "## 2026-11-26 09:15 · proj · yeni1234") {
		t.Fatalf("yeni kart en üste, proje etiketiyle:\n%v", cards)
	}
	for _, want := range []string{"Ilk istek: hakedis ekranini bitir", "Son istek: testleri kos", "Yer: `~/Dev/proj`"} {
		if !strings.Contains(cards[0], want) {
			t.Errorf("kart %q içermeli:\n%s", want, cards[0])
		}
	}
	// Aynı oturum yeniden kapanırsa kartı değişir, çoğalmaz; en çok 5 kart kalır.
	flush("yeni1234aaaa", "hakedis ekranini bitir", "commit hazirla")
	for i := 0; i < 4; i++ {
		flush("oturum"+itoa(i)+"xxxxxx", "is "+itoa(i), "son "+itoa(i))
	}
	cards = splitCards(profileText(mem, "Son-Oturum.md"))
	if len(cards) != handoffKeep {
		t.Errorf("en çok %d kart: %d", handoffKeep, len(cards))
	}
	if n := strings.Count(profileText(mem, "Son-Oturum.md"), "yeni1234"); n != 1 {
		t.Errorf("aynı oturumun kartı tek olmalı: %d", n)
	}
}

func TestHookIndexEnvelopeBudget(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	// Gerçek risk: açıklamalı harita 16.000'lik harita bütçesine sığıyor ama
	// Claude Code'un 10.000 tavanını aşıyor (yapit 2026-11-25: 9.725 ve büyüyor).
	long := strings.Repeat("uzun aciklama metni ", 12)
	for i := 0; i < 90; i++ {
		writeFile(t, filepath.Join(proj, ".memory", "facts", "not-"+itoa(i)+".md"),
			"---\ntitle: N\ndescription: "+long+"\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	}
	env, out, _ := testEnv()
	HookIndex(env, proj)
	ctx := hookContext(t, out.String())
	if n := len([]rune(ctx)); n > 10000 {
		t.Errorf("enjeksiyon Claude Code'un 10.000 karakter tavanını aşmamalı: %d", n)
	}
	if !strings.Contains(ctx, "KISISEL KATMAN") {
		t.Errorf("referans satırı tavan yüzünden düşmemeli:\n%s", ctx[len(ctx)-400:])
	}
}

func TestSessionStartSources(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	run := func(hook func(Env, string) int, source string) string {
		env, out, _ := testEnv()
		env.In = strings.NewReader(`{"source":"` + source + `"}`)
		hook(env, proj)
		return out.String()
	}
	if got := run(HookIndex, "resume"); strings.TrimSpace(got) != "" {
		t.Errorf("resume'da harita ikinci kez basılmamalı:\n%s", got)
	}
	if got := run(HookIndex, "compact"); !strings.Contains(got, "KANONIK") {
		t.Errorf("compact sonrası harita yeniden gelmeli:\n%s", got)
	}
	// Kirli çalışma ağacı: başlangıçta uyarır, compact'ta (aynı oturum) uyarmaz.
	gitOK(t, proj, "init", "--quiet")
	writeFile(t, filepath.Join(proj, "kirli.txt"), "x\n")
	if got := run(HookCaptureCheck, "startup"); !strings.Contains(got, "CAPTURE") {
		t.Errorf("başlangıçta kapı uyarmalı:\n%s", got)
	}
	if got := run(HookCaptureCheck, "compact"); strings.TrimSpace(got) != "" {
		t.Errorf("compact aynı oturumdur, 'önceki oturum' uyarısı yanlış:\n%s", got)
	}
}

func TestCloseInfersGlobalLayerFromNotePath(t *testing.T) {
	home, mem := globalHome(t)
	proj := globalProject(t, home, "")
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: proj, Notes: []string{"~/.memory/facts/tarayici.md"}}); code != 0 {
		t.Fatalf("--layer olmadan genel not kapanmalı: %d\n%s", code, out.String())
	}
	if log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl")); !strings.Contains(log, "facts/tarayici.md") {
		t.Errorf("kayıt genel hafızaya düşmeli:\n%s", log)
	}
}

func TestRecallSeenPerAgent(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	t.Cleanup(func() { resetSessionMarkers("oturum-r") })
	recall := func(agent string) string {
		env, out, _ := testEnv()
		env.In = strings.NewReader(`{"session_id":"oturum-r","agent_id":"` + agent + `","cwd":"` +
			filepath.ToSlash(proj) + `","tool_input":{"file_path":"` +
			filepath.ToSlash(filepath.Join(proj, "app", "hakedis.py")) + `"}}`)
		HookRecall(env, "")
		return out.String()
	}
	if got := recall("alt-ajan"); !strings.Contains(got, "hakedis.md") {
		t.Fatalf("alt ajan notu görmeli:\n%s", got)
	}
	if got := recall(""); !strings.Contains(got, "hakedis.md") {
		t.Errorf("alt ajanın gördüğü not lider ajandan gizlenmemeli:\n%s", got)
	}
	if got := recall(""); strings.TrimSpace(got) != "" {
		t.Errorf("lider aynı notu ikinci kez almamalı:\n%s", got)
	}
	resetSessionMarkers("oturum-r") // compact
	if got := recall(""); !strings.Contains(got, "hakedis.md") {
		t.Errorf("compact sonrası not yeniden gelmeli:\n%s", got)
	}
}
