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
// sorusu) bütçeyle gelir; proje oturumu ondan bedel ödemez.

func profileHome(t *testing.T) (home, mem string) {
	t.Helper()
	home, mem = globalHome(t)
	old := profileNow
	profileNow = func() time.Time { return time.Date(2026, 11, 25, 14, 30, 0, 0, time.FixedZone("TRT", 3*3600)) }
	t.Cleanup(func() { profileNow = old })
	writeFile(t, filepath.Join(mem, "profil", "Kimlik.md"),
		"# Kimlik\n\n<!-- yonerge -->\n\n- Hitap: Onur\n- Is: yapi denetim yazilimi\n")
	writeFile(t, filepath.Join(mem, "profil", "Kurallar.md"),
		"# Kurallar\n\n- Talimatsiz commit yok — kullanici karar verir.\n"+
			"- [kapsam: proj] Testleri tam suitle kos — kismi kosu yanilttı.\n"+
			"- [kapsam: baska] Baska projeye ozel kural.\n")
	writeFile(t, filepath.Join(mem, "profil", "Son-Oturum.md"),
		"# Son oturum\n\n## 2026-11-25 12:00 · tarayici · abcd1234\n\nHP tarayici eSCL'e alindi.\n\n"+
			"## 2026-11-24 09:00 · rdp · ffff0000\n\nESKI KART\n")
	writeFile(t, filepath.Join(mem, "profil", "Konular.md"),
		"# Konular\n\n### Genel katman\n**Durum:** Faz 2\nuzun ayrinti satiri\n**Sonraki adım:** kimlik testleri\n")
	return home, mem
}

func TestProfileBlockShapes(t *testing.T) {
	_, mem := profileHome(t)
	g, _ := store.GlobalContext()
	_ = mem
	block := ProfileBlock(g, "proj", "abcd1234ef", profileBudget, false)
	for _, want := range []string{
		"KIMLIK PAKETI", "oturum=abcd1234;", "simdi=2026-11-25 14:30 +03:00",
		"Hitap: Onur", "Talimatsiz commit yok", "[kapsam: proj] Testleri",
		"HP tarayici eSCL'e alindi", "### Genel katman", "**Durum:** Faz 2", "**Sonraki adım:** kimlik testleri",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("blok %q içermeli:\n%s", want, block)
		}
	}
	for _, not := range []string{"yonerge", "Baska projeye ozel", "ESKI KART", "uzun ayrinti"} {
		if strings.Contains(block, not) {
			t.Errorf("blok %q içermemeli:\n%s", not, block)
		}
	}
	// Proje dışında projeye etiketli kural düşer, genel kural kalır.
	outside := ProfileBlock(g, "", "", profileBudget, false)
	if strings.Contains(outside, "[kapsam: proj]") || !strings.Contains(outside, "Talimatsiz commit") {
		t.Errorf("proje dışında yalnız etiketsiz kurallar:\n%s", outside)
	}
}

func TestProfileBudgetFloorsAndMarker(t *testing.T) {
	_, mem := profileHome(t)
	var rules strings.Builder
	rules.WriteString("# Kurallar\n\n- ILK KURAL\n")
	for i := 0; i < 200; i++ {
		rules.WriteString("- ara kural dolgu metni dolgu metni dolgu metni " + itoa(i) + "\n")
	}
	rules.WriteString("- EN YENI KURAL\n")
	writeFile(t, filepath.Join(mem, "profil", "Kurallar.md"), rules.String())
	g, _ := store.GlobalContext()
	block := ProfileBlock(g, "", "", 2000, false)
	if n := len([]rune(block)); n > 2000+900 { // başlık + bakım satırı bütçe dışı
		t.Errorf("blok bütçeyi aşmamalı: %d", n)
	}
	if !strings.Contains(block, "kirpildi") || !strings.Contains(block, "~/.memory/profil/Kurallar.md") {
		t.Errorf("kırpma açıkça işaretlenmeli, kaynak gösterilmeli:\n%s", block)
	}
	if !strings.Contains(block, "ILK KURAL") || !strings.Contains(block, "EN YENI KURAL") {
		t.Errorf("kurallar baş+son korunmalı (en yeni en altta):\n%s", block)
	}
	if !strings.Contains(block, "Hitap: Onur") || !strings.Contains(block, "HP tarayici") {
		t.Errorf("asgari paylar diğer dosyaları korumalı:\n%s", block)
	}
}

func TestAllocateFitsAndRedistributes(t *testing.T) {
	if got := allocate([]int{10, 20, 30, 40}, 1000); got[3] != 40 {
		t.Errorf("sığınca hepsi tam: %v", got)
	}
	got := allocate([]int{50, 5000, 100, 100}, 1000)
	sum := 0
	for _, a := range got {
		sum += a
	}
	if sum != 1000 || got[0] != 50 || got[2] != 100 || got[3] != 100 {
		t.Errorf("küçükler tam, artan büyüğe: %v (toplam %d)", got, sum)
	}
}

func TestProfileEmptyOnboardsOnlyWhenAsked(t *testing.T) {
	globalHome(t)
	g, _ := store.GlobalContext()
	if b := ProfileBlock(g, "", "", profileBudget, false); b != "" {
		t.Errorf("boş paket sessiz olmalı: %q", b)
	}
	if b := ProfileBlock(g, "", "", profileBudget, true); !strings.Contains(b, "en cok 3 kisa soru") {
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
	for _, not := range []string{"KIMLIK PAKETI", "Hitap: Onur", "HP tarayici", "Genel katman", "Baska projeye"} {
		if strings.Contains(inside, not) {
			t.Errorf("proje oturumu %q için bedel ödememeli:\n%s", not, inside)
		}
	}
	// Kurallar her oturumda geçerlidir: genel + bu projeye etiketli olanlar gelir.
	for _, want := range []string{"KISISEL KURALLAR", "Talimatsiz commit yok", "[kapsam: proj] Testleri"} {
		if !strings.Contains(inside, want) {
			t.Errorf("proje oturumu %q içermeli:\n%s", want, inside)
		}
	}
}

func TestHookPromptContinuityOnly(t *testing.T) {
	home, _ := profileHome(t)
	proj := globalProject(t, home, "")
	prompt := func(text string) string {
		env, out, _ := testEnv()
		env.In = strings.NewReader(`{"session_id":"s1","cwd":"` + filepath.ToSlash(proj) +
			`","prompt":` + jsonString(text) + `}`)
		HookPrompt(env, "")
		return out.String()
	}
	if got := prompt("Nerede kalmıştık?"); !strings.Contains(got, "Hitap: Onur") ||
		!strings.Contains(got, "[kapsam: proj]") || !strings.Contains(got, "UserPromptSubmit") {
		t.Errorf("devam sorusu kimlik paketini (proje kuralıyla) getirmeli:\n%s", got)
	}
	if got := prompt("beni HATIRLIYOR musun"); !strings.Contains(got, "KIMLIK PAKETI") {
		t.Errorf("büyük/küçük harf ve aksan fark etmemeli:\n%s", got)
	}
	for _, sessiz := range []string{"hakedis hesabini duzelt", "tamam devam",
		"<task-notification>nerede kaldik</task-notification>"} {
		if got := prompt(sessiz); strings.TrimSpace(got) != "" {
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

func TestBootstrapGlobalScaffoldsIdentityPackage(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, home)
	// Var olan kimlik dosyası ezilmez.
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
	cfg := readFile(t, filepath.Join(mem, "ctx.yaml"))
	if !strings.Contains(cfg, "skip_dirs: [profil]") {
		t.Errorf("profil not sayılmamalı (skip_dirs):\n%s", cfg)
	}
	env, out, _ = testEnv()
	BootstrapGlobal(env, GlobalBootstrapOptions{})
	if strings.Count(readFile(t, filepath.Join(mem, "ctx.yaml")), "skip_dirs") != 1 {
		t.Errorf("ikinci koşum skip_dirs'ü tekrar eklememeli:\n%s", readFile(t, filepath.Join(mem, "ctx.yaml")))
	}
	// Kimlik dosyaları not değildir: validate onları frontmatter'sız diye suçlamaz.
	if fs, _ := Check(mem, false); containsMsg(fs, "frontmatter") {
		t.Errorf("profil/ not sayılmamalı: %v", fs)
	}
	if raw := readFile(t, filepath.Join(home, ".claude", "settings.json")); !strings.Contains(raw, "UserPromptSubmit") ||
		!strings.Contains(raw, "hook prompt") {
		t.Error("devam sorusu kancası kurulmalı")
	}
}
