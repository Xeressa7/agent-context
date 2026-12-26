package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// Genel katman: proje hafızasına ek olarak her oturumda görünen tek bir kişisel
// hafıza. Sözler: proje oturumunda misafirdir (küçük, etiketli, "kanonik"
// demez); proje dışında tek ve birincil katmandır; cwd'ye hiçbir şey yazmaz.

// globalHome kurar: sahte HOME, içinde kind: personal bir ~/.memory, ve
// CTX_GLOBAL onu gösterir.
func globalHome(t *testing.T) (home, mem string) {
	t.Helper()
	home = t.TempDir()
	fakeHome(t, home)
	mem = filepath.Join(home, ".memory")
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "kind: personal\nproject: kisisel\n")
	writeFile(t, filepath.Join(mem, "README.md"), "# kisisel\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# devam\n")
	writeFile(t, filepath.Join(mem, "facts", "tarayici.md"),
		"---\ntitle: Tarayici\ndescription: HP tarayici eSCL ile calisir\nstatus: active\nupdated: 2026-08-13\n---\n\n"+
			"## Geçerli\n\nAyar `/etc/sane.d/airscan.conf` ve kabuk `~/.zshrc` dosyasinda.\n")
	t.Setenv("CTX_GLOBAL", mem)
	return home, mem
}

// globalProject: genel katmanın yanında sıradan bir proje hafızası.
func globalProject(t *testing.T, home, manifestExtra string) string {
	t.Helper()
	proj := filepath.Join(home, "Dev", "proj")
	writeFile(t, filepath.Join(proj, "context.yaml"),
		"version: 1\nproject: proj\nmemory_path: .memory\nscope: [current]\n"+manifestExtra)
	pmem := filepath.Join(proj, ".memory")
	writeFile(t, filepath.Join(pmem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(pmem, "tasks", "OPEN.md"), "x\n")
	writeFile(t, filepath.Join(pmem, "sessions", "CURRENT.md"), "x\n")
	writeFile(t, filepath.Join(pmem, "facts", "hakedis.md"),
		"---\ntitle: Hakedis\ndescription: hakedis tarayici disi proje notu\nstatus: active\nupdated: 2026-08-13\n---\n\n"+
			"`app/hakedis.py` hesaplar.\n")
	return proj
}

func hookContext(t *testing.T, out string) string {
	t.Helper()
	if strings.TrimSpace(out) == "" {
		return ""
	}
	var zarf map[string]any
	if err := json.Unmarshal([]byte(out), &zarf); err != nil {
		t.Fatalf("zarf JSON olmalı: %v\n%s", err, out)
	}
	return zarf["hookSpecificOutput"].(map[string]any)["additionalContext"].(string)
}

func TestOversizedProjectKeepsPersonalReference(t *testing.T) {
	ref := "KISISEL KATMAN: ctx recap --layer genel"
	project := "KANONIK\n" + strings.Repeat("ş", 9700)
	got := fitWithTail(project, sectionSep+ref)
	if !strings.HasPrefix(got, "KANONIK") || !strings.HasSuffix(got, ref) || len([]rune(got)) > envelopeBudget {
		t.Fatalf("kişisel referans veya bağlam bütçesi kayboldu: %d", len([]rune(got)))
	}
}

func TestHookIndexComposesProjectAndGlobal(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	env, out, _ := testEnv()
	if code := HookIndex(env, proj); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	ctx := hookContext(t, out.String())
	for _, want := range []string{"KANONIK HAFIZA HARITASI", "hakedis.md", "KISISEL KATMAN", "~/.memory", "--layer genel"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("bağlam %q içermeli:\n%s", want, ctx)
		}
	}
	// Proje oturumunda kişisel katman yalnız bir referanstır: harita yok.
	_, ref, _ := strings.Cut(ctx, "KISISEL KATMAN")
	if strings.Contains(ref, "tarayici") || len(ref) > 450 {
		t.Errorf("kişisel katman proje oturumunda tek satır referans olmalı (%d karakter):\n%s", len(ref), ref)
	}
	if strings.Count(ctx, "KANONIK") != 1 {
		t.Errorf("yalnız proje haritası kanonik der:\n%s", ctx)
	}
	if strings.Index(ctx, "KANONIK") > strings.Index(ctx, "KISISEL KATMAN") {
		t.Errorf("proje bölümü önce gelmeli")
	}

	// global_layer: full haritayı geri açar (yalnız adlar).
	writeFile(t, filepath.Join(proj, "context.yaml"),
		"version: 1\nproject: proj\nmemory_path: .memory\nscope: [current]\nglobal_layer: full\n")
	env, out, _ = testEnv()
	HookIndex(env, proj)
	full := hookContext(t, out.String())
	if !strings.Contains(full, "tarayici") || strings.Contains(full, "HP tarayici eSCL") {
		t.Errorf("full: kişisel harita yalnız adlarla gelmeli:\n%s", full)
	}
}

func TestHookIndexGlobalPrimaryOutsideProject(t *testing.T) {
	home, _ := globalHome(t)
	elsewhere := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	env, out, _ := testEnv()
	HookIndex(env, elsewhere)
	ctx := hookContext(t, out.String())
	if !strings.Contains(ctx, "KISISEL HAFIZA HARITASI") || !strings.Contains(ctx, "HP tarayici eSCL") {
		t.Errorf("proje dışında kişisel harita birincil ve tam olmalı:\n%s", ctx)
	}
	if strings.Contains(ctx, "KANONIK HAFIZA") || strings.Contains(ctx, "git log") {
		t.Errorf("kişisel haritada kod-projesi çerçevesi olmamalı:\n%s", ctx)
	}
}

func TestHookIndexGlobalLayerOff(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "global_layer: off\n")
	env, out, _ := testEnv()
	HookIndex(env, proj)
	if ctx := hookContext(t, out.String()); strings.Contains(ctx, "KISISEL") {
		t.Errorf("global_layer: off kişisel katmanı kapatmalı:\n%s", ctx)
	}
}

func TestSearchProjectOnlyByDefault(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	// Proje içinde varsayılan arama yalnız projedir: kişisel katman bedava değil.
	env, out, _ := testEnv()
	if code := Search(env, SearchOptions{Query: "tarayici", Repo: proj, Top: 8}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "facts/hakedis.md") || strings.Contains(got, "~/.memory") {
		t.Errorf("proje araması kişisel katmanı karıştırmamalı:\n%s", got)
	}
	env, out, _ = testEnv()
	Search(env, SearchOptions{Query: "eSCL", Repo: proj, Top: 8})
	if got := out.String(); !strings.Contains(got, "--layer genel") {
		t.Errorf("projede sonuç yoksa kişisel katman ipucu verilmeli:\n%s", got)
	}
	// Proje dışında kişisel katman birincildir, yolları evden yazılır.
	env, out, _ = testEnv()
	Search(env, SearchOptions{Query: "tarayici", Repo: home, Top: 8})
	if got := out.String(); !strings.Contains(got, "~/.memory/facts/tarayici.md") {
		t.Errorf("kişisel sonuç ev yoluyla yazılmalı:\n%s", got)
	}

	env, out, _ = testEnv()
	Search(env, SearchOptions{Query: "tarayici", Repo: proj, Top: 8, Layer: "genel"})
	if got := out.String(); strings.Contains(got, "hakedis") || !strings.Contains(got, "tarayici.md") {
		t.Errorf("--layer genel yalnız kişisel katman:\n%s", got)
	}
}

func TestCloseLayerGlobalRecordsInGlobalMemory(t *testing.T) {
	home, mem := globalHome(t)
	proj := globalProject(t, home, "")
	env, out, _ := testEnv()
	// Harita yolu biçimi (~/.memory/...) de kabul edilir, göreli kaydedilir.
	if code := Close(env, CloseOptions{Repo: proj, Layer: "genel",
		Notes: []string{"~/.memory/facts/tarayici.md"}}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"facts/tarayici.md"`) || !strings.Contains(log, `"kisisel"`) {
		t.Errorf("kayıt genel hafızaya, göreli yol ve katman adıyla düşmeli:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(proj, ".memory", "sessions", "capture-log.jsonl")); err == nil {
		t.Error("proje hafızasına kayıt düşmemeli")
	}
}

// Kişisel hafızada kod yok: $HOME altındaki kirli repolar (.nvm, .oh-my-zsh)
// kapıyı her oturumda açıyordu. Kapı kişisel katmanda hiç çalışmaz.
func TestCaptureCheckSilentForPersonal(t *testing.T) {
	home, _ := globalHome(t)
	dirty := filepath.Join(home, ".oh-my-zsh")
	if err := os.MkdirAll(dirty, 0o755); err != nil {
		t.Fatal(err)
	}
	gitOK(t, dirty, "init", "--quiet")
	writeFile(t, filepath.Join(dirty, "kirli.txt"), "x\n")
	chdir(t, home) // kanca ev dizininden koşar: süreç cwd'si de orası
	env, out, _ := testEnv()
	if code := HookCaptureCheck(env, ""); code != 0 || strings.TrimSpace(out.String()) != "" {
		t.Errorf("kişisel katmanda capture kapısı sessiz olmalı: %d %q", code, out.String())
	}
}

func TestRecallGlobalExactPathOnly(t *testing.T) {
	home, _ := globalHome(t)
	proj := globalProject(t, home, "")
	recall := func(file string) string {
		env, out, _ := testEnv()
		payload := `{"session_id":"","cwd":"` + filepath.ToSlash(proj) + `","tool_input":{"file_path":"` +
			filepath.ToSlash(file) + `"}}`
		env.In = strings.NewReader(payload)
		HookRecall(env, "")
		return hookContext(t, out.String())
	}
	// Uzantısız dotfile, ~ ile anılmış: tam yol eşleşir.
	if got := recall(filepath.Join(home, ".zshrc")); !strings.Contains(got, "~/.memory/facts/tarayici.md") {
		t.Errorf("~/.zshrc kişisel notu getirmeli:\n%s", got)
	}
	// Sürücüsüz yol Windows'ta mutlak değildir.
	if got := recall("/etc/sane.d/airscan.conf"); !isWindows() && !strings.Contains(got, "tarayici.md") {
		t.Errorf("mutlak yol kişisel notu getirmeli:\n%s", got)
	}
	// Yalnız ad eşleşmesi kişisel katmanda yok.
	if got := recall(filepath.Join(proj, "airscan.conf")); strings.Contains(got, "tarayici.md") {
		t.Errorf("başka yerdeki aynı adlı dosya kişisel notu getirmemeli:\n%s", got)
	}
	// Proje hatırlatması aynen çalışır.
	if got := recall(filepath.Join(proj, "app", "hakedis.py")); !strings.Contains(got, "hakedis.md") {
		t.Errorf("proje notu gelmeli:\n%s", got)
	}
}

func TestStaleNoopOnPersonal(t *testing.T) {
	home, _ := globalHome(t)
	env, out, _ := testEnv()
	if code := Stale(env, StaleOptions{Repo: home}); code != 0 || !strings.Contains(out.String(), "kisisel") {
		t.Errorf("kişisel hafızada stale çalışmaz: %d %s", code, out.String())
	}
}

// Kişisel hafıza özeldir: kök + dizinler 0700, dosyalar 0600.
func TestBootstrapGlobalPrivatePermissions(t *testing.T) {
	if isWindows() {
		t.Skip("Windows'ta izin biti yok")
	}
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(home, "proje")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, cwd)
	env, out, _ := testEnv()
	if code := BootstrapGlobal(env, GlobalBootstrapOptions{}); code != 0 {
		t.Fatalf("exit = %d:\n%s", code, out.String())
	}
	mem := filepath.Join(home, ".memory")
	for _, d := range []string{mem, filepath.Join(mem, "facts"), filepath.Join(mem, profileDir)} {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s izni %o, 0700 beklenir", d, info.Mode().Perm())
		}
	}
	for _, f := range []string{
		filepath.Join(mem, "README.md"),
		filepath.Join(mem, "tasks", "OPEN.md"),
		filepath.Join(mem, "sessions", "CURRENT.md"),
		filepath.Join(mem, profileDir, "Kimlik.md"),
		filepath.Join(mem, profileDir, "Kurallar.md"),
	} {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s izni %o, 0600 beklenir", f, info.Mode().Perm())
		}
	}
}

func TestBootstrapGlobalIdempotentAndWritesNothingInCwd(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "") // config'ten çözülsün
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(home, "bir", "yer")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, cwd)

	env, out, _ := testEnv()
	if code := BootstrapGlobal(env, GlobalBootstrapOptions{}); code != 0 {
		t.Fatalf("exit = %d:\n%s", code, out.String())
	}
	mem := filepath.Join(home, ".memory")
	if cfg := readFile(t, filepath.Join(home, ".config", "agent-context", "config.yaml")); !strings.Contains(cfg, "global_memory: ~/.memory") {
		t.Errorf("config:\n%s", cfg)
	}
	if c := readFile(t, filepath.Join(mem, "ctx.yaml")); !strings.Contains(c, "kind: personal") {
		t.Errorf("ctx.yaml kind: personal taşımalı:\n%s", c)
	}
	if !pendingIgnored(mem) {
		t.Error("ham dökümler git dışı olmalı")
	}
	if !strings.Contains(settingsCommands(t, home), "hook index") {
		t.Error("kancalar kurulmalı")
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "context.yaml", ".gitignore", ".claude", ".agents"} {
		for _, dir := range []string{cwd, home} {
			if dir == home && name == ".claude" {
				continue // settings.json orada; skill dizini olmamalı
			}
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				t.Errorf("%s yazılmamalı: %s", name, filepath.Join(dir, name))
			}
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills")); err == nil {
		t.Error("kullanıcı düzeyi skill kurulmamalı (proje skill'ini gölgeler)")
	}
	if g, ok := store.GlobalContext(); !ok || g.MemoryPath != mem {
		t.Errorf("config'ten genel katman çözülmeli: %+v", g)
	}

	env, out, _ = testEnv()
	if code := BootstrapGlobal(env, GlobalBootstrapOptions{}); code != 0 {
		t.Fatalf("ikinci koşum exit = %d:\n%s", code, out.String())
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "+ ") {
			t.Errorf("ikinci koşum bir şey eklememeli: %q", line)
		}
	}

	// Başka hafızayı gösteren config ezilmez.
	if code, _ := ensureGlobalConfig(filepath.Join(home, "baska"), true); code != 1 {
		t.Errorf("farklı global_memory ezilmemeli, kod 1 beklenir: %d", code)
	}
}

// completeStructure kırık symlinki "yok" saymaz: hedefe yazmaz, uyarır.
func TestCompleteStructureLeavesBrokenSymlinkUntouched(t *testing.T) {
	root := t.TempDir()
	mem := filepath.Join(root, "mem")
	if err := os.MkdirAll(mem, 0o700); err != nil {
		t.Fatal(err)
	}
	hedef := filepath.Join(root, "hedef.md")
	link := filepath.Join(mem, "README.md")
	if err := os.Symlink(hedef, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	out := strings.Join(completeStructure(mem, true), "\n")
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("kırık symlink korunmalı: %v %v", info, err)
	}
	if _, err := os.Stat(hedef); !os.IsNotExist(err) {
		t.Errorf("symlink hedefi oluşturulmamalı (err=%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(mem, "tasks", "OPEN.md")); err != nil {
		t.Errorf("normal eksik dosya oluşmalı: %v", err)
	}
	if !strings.Contains(out, "README.md symlink") || !strings.Contains(out, "DOKUNULMADI") {
		t.Errorf("symlink uyarısı raporda olmalı:\n%s", out)
	}
}

// Genel kurulumda .gitignore symlink ise (kırık dahil) hedefi değiştirilmez,
// hedef dosya yaratılmaz; uyarı verilir.
func TestBootstrapGlobalLeavesSymlinkGitignoreUntouched(t *testing.T) {
	if isWindows() {
		t.Skip("symlink kurulumu Windows'ta farklı")
	}
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(home, "proje")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, cwd)
	mem := filepath.Join(home, ".memory")
	if err := os.MkdirAll(mem, 0o700); err != nil {
		t.Fatal(err)
	}
	hedef := filepath.Join(home, "gitignore-hedef")
	link := filepath.Join(mem, ".gitignore")
	if err := os.Symlink(hedef, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	env, out, _ := testEnv()
	BootstrapGlobal(env, GlobalBootstrapOptions{})
	if _, err := os.Stat(hedef); !os.IsNotExist(err) {
		t.Errorf("symlink hedefi oluşturulmamalı (err=%v)", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink .gitignore korunmalı: %v %v", info, err)
	}
	if !strings.Contains(out.String(), "! .gitignore symlink — DOKUNULMADI") {
		t.Errorf("symlink uyarısı raporda olmalı:\n%s", out.String())
	}
}

// scaffoldMemory mevcut .gitignore symlink'ine de dokunmaz.
func TestScaffoldMemoryLeavesSymlinkGitignoreUntouched(t *testing.T) {
	if isWindows() {
		t.Skip("symlink kurulumu Windows'ta farklı")
	}
	root := t.TempDir()
	mem := filepath.Join(root, "mem")
	if err := os.MkdirAll(mem, 0o700); err != nil {
		t.Fatal(err)
	}
	hedef := filepath.Join(root, "hedef-gitignore")
	link := filepath.Join(mem, ".gitignore")
	if err := os.Symlink(hedef, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	warnings, err := scaffoldMemory(mem, "kisisel", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hedef); !os.IsNotExist(err) {
		t.Errorf("symlink hedefi oluşturulmamalı (err=%v)", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink .gitignore korunmalı: %v %v", info, err)
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "! .gitignore symlink — DOKUNULMADI") {
		t.Errorf("symlink uyarısı raporda olmalı: %v", warnings)
	}
}

// settings.json yazılamazsa BootstrapGlobal 1 döner.
func TestBootstrapGlobalInstallFailureExitCode(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "settings.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(home, "proje")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, cwd)
	env, out, _ := testEnv()
	if code := BootstrapGlobal(env, GlobalBootstrapOptions{}); code != 1 {
		t.Errorf("settings.json yazılamazken exit = %d, beklenen 1:\n%s", code, out.String())
	}
}
