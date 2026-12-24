package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Capture kararı: yargı ajanın, disiplin aracın. "Durable bulgu yok" geçerli
// karar, karar vermemek geçersiz. Kayıt sessions/capture-log.jsonl'dedir.

func closeArea(t *testing.T) (repo, mem string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "proj")
	mem = filepath.Join(root, "mem")
	gitOK(t, root, "init", "--quiet", "proj")
	writeFile(t, filepath.Join(repo, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../mem\nrole: current\n")
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# devam\n")
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "commit", "-qm", "ilk")
	return repo, mem
}

func TestClosePendingDecision(t *testing.T) {
	env, out, _ := testEnv()
	repo, _ := closeArea(t)
	writeFile(t, filepath.Join(repo, "kirli.txt"), "is\n")
	if code := Close(env, CloseOptions{Repo: repo}); code != 1 {
		t.Fatalf("kararsız exit = %d, 1 olmalı", code)
	}
	if got := out.String(); !strings.Contains(got, "KARAR BEKLENIYOR") {
		t.Errorf("çıktı %q", got)
	}
}

func TestCloseNone(t *testing.T) {
	env, out, _ := testEnv()
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(repo, "kirli.txt"), "is\n")
	if code := Close(env, CloseOptions{Repo: repo, None: true, NoneReason: "deneme"}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	for _, want := range []string{`"karar": "none"`, `"gerekce": "deneme"`} {
		if !strings.Contains(log, want) {
			t.Errorf("kayıt %q içermiyor: %s", want, log)
		}
	}
	// Karar sonrası kontrol susar.
	env2, _, _ := testEnv()
	if code := Close(env2, CloseOptions{Repo: repo, Check: true}); code != 0 {
		t.Errorf("kararlı kontrol 0 dönmeli")
	}
}

func TestCloseNotes(t *testing.T) {
	env, _, _ := testEnv()
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(mem, "facts", "a.md"), "---\ntitle: A\ndescription: x\n---\n\ngovde\n")

	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"yok.md"}}); code != 2 {
		t.Errorf("olmayan not exit = %d, 2 olmalı", code)
	}
	env2, out2, _ := testEnv()
	if code := Close(env2, CloseOptions{Repo: repo, Notes: []string{"facts/a.md"}}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out2.String())
	}
	if got := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl")); !strings.Contains(got, `"karar": "captured"`) {
		t.Errorf("kayıt:\n%s", got)
	}
}

// --note yolu hafıza kökünün dışına çıkamaz: göreli `..`, kök dışına symlink,
// dizin ve olmayan not reddedilir; kaydedilen yol hafızaya göre normalize edilir.
func TestCloseNotePathValidation(t *testing.T) {
	repo, mem := closeArea(t)
	root := filepath.Dir(mem)

	// Kök dışında, gerçekten var olan not: `../dis.md` kaçışı olmamalı.
	dis := filepath.Join(root, "dis.md")
	writeFile(t, dis, "---\ntitle: Dis\ndescription: x\n---\n\ngovde\n")
	writeFile(t, filepath.Join(mem, "facts", "a.md"), "---\ntitle: A\ndescription: x\n---\n\ngovde\n")
	// İçeride gibi görünen ama kök dışını gösteren symlink.
	link := filepath.Join(mem, "facts", "link.md")
	linkErr := os.Symlink(dis, link)
	// Dizin not değildir.
	if err := os.MkdirAll(filepath.Join(mem, "facts", "dizin.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	bad := []string{"../dis.md", "facts/../../dis.md", "facts/dizin.md", "facts/yok.md",
		filepath.ToSlash(dis)}
	if linkErr == nil {
		bad = append(bad, "facts/link.md")
	}
	for _, note := range bad {
		e, o, _ := testEnv()
		if code := Close(e, CloseOptions{Repo: repo, Notes: []string{note}}); code != 2 {
			t.Errorf("%s reddedilmeli, exit = %d: %s", note, code, o.String())
			continue
		}
		if got := o.String(); !strings.Contains(got, "hafizada bulunmayan not(lar)") {
			t.Errorf("%s için hata satırı bekleniyordu: %q", note, got)
		}
	}
	if _, err := os.Stat(filepath.Join(mem, "sessions", "capture-log.jsonl")); err == nil {
		t.Fatal("geçersiz notlarla capture kaydı yazılmamalı")
	}

	// Normal göreli not kabul; kayıt hafızaya göre slash'lı normalize edilir.
	e, o, _ := testEnv()
	if code := Close(e, CloseOptions{Repo: repo, Notes: []string{"./facts/a.md"}}); code != 0 {
		t.Fatalf("geçerli not exit = %d: %s", code, o.String())
	}
	// Mutlak yol da hafıza içindeyse kabul edilir.
	e2, o2, _ := testEnv()
	if code := Close(e2, CloseOptions{Repo: repo,
		Notes: []string{filepath.ToSlash(filepath.Join(mem, "facts", "a.md"))}}); code != 0 {
		t.Fatalf("mutlak hafıza yolu exit = %d: %s", code, o2.String())
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"notlar": ["facts/a.md"]`) {
		t.Errorf("kayıt normalize yol içermeli:\n%s", log)
	}
	if strings.Contains(log, "./facts") || strings.Contains(log, mem) {
		t.Errorf("kayıt normalize olmalı:\n%s", log)
	}
}

// `~/.memory/facts/x.md` biçimi de kabul edilir (genel katman yolu).
func TestCloseNoteTildeAbsolute(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	mem := filepath.Join(home, ".memory")
	repo := filepath.Join(root, "proj")
	fakeHome(t, home)
	t.Setenv("CTX_GLOBAL", "off")
	writeFile(t, filepath.Join(repo, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../home/.memory\nrole: current\n")
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(mem, "facts", "b.md"),
		"---\ntitle: B\ndescription: x\n---\n\ngovde\n")
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"~/.memory/facts/b.md"}}); code != 0 {
		t.Fatalf("tilde yol exit = %d: %s", code, out.String())
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"notlar": ["facts/b.md"]`) {
		t.Errorf("tilde yol hafızaya göre kaydedilmeli:\n%s", log)
	}
}

// `close --note` haritayı tazelemek için tüketici AGENTS.md'sini değiştirir;
// kayıttaki kirli sayısı bu değişimden SONRA hesaplanmalı ki hemen ardından
// aynı HEAD'de `--check` yeniden uyarı vermesin.
func TestCloseCheckAfterNoteRefresh(t *testing.T) {
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(repo, "AGENTS.md"),
		"# A\n\n<!-- ctx:index:basla -->\neski\n<!-- ctx:index:bitir -->\n")
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "commit", "-qm", "agents")
	writeFile(t, filepath.Join(mem, "facts", "yeni.md"),
		"---\ntitle: Yeni\ndescription: yeni not\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")

	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/yeni.md"}}); code != 0 {
		t.Fatalf("close exit = %d: %s", code, out.String())
	}
	if got := readFile(t, filepath.Join(repo, "AGENTS.md")); !strings.Contains(got, "`yeni.md`") {
		t.Fatalf("harita tazelenmedi:\n%s", got)
	}
	env2, out2, _ := testEnv()
	if code := Close(env2, CloseOptions{Repo: repo, Check: true}); code != 0 {
		t.Errorf("refresh sonrası hemen --check 0 dönmeli, %d: %s", code, out2.String())
	}
}

// refreshIndex kilit/zaman aşımı hatasını yutmaz: uyarı basılır, karar yine
// loga yazılır ve Close sıfırdan farklı döner.
func TestCloseReportsRefreshFailure(t *testing.T) {
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(repo, "AGENTS.md"),
		"# A\n\n<!-- ctx:index:basla -->\neski\n<!-- ctx:index:bitir -->\n")
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "commit", "-qm", "agents")
	writeFile(t, filepath.Join(mem, "facts", "yeni.md"),
		"---\ntitle: Yeni\ndescription: yeni not\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")

	unlock, err := tryFlushLock(repo)
	if err != nil {
		t.Fatal(err)
	}
	if unlock == nil {
		t.Fatal("kilit alınamadı (test ortamı)")
	}
	defer func() { _ = unlock() }()

	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/yeni.md"}}); code != 1 {
		t.Errorf("refresh hatasında exit = %d, 1 olmalı: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "harita tazelenemedi") {
		t.Errorf("refresh hatası raporlanmalı: %q", got)
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"karar": "captured"`) {
		t.Errorf("karar loga yazılmalıydı:\n%s", log)
	}
}

// Hedef AGENTS.md okunamıyorsa (izin) refreshIndex bunu yutmaz: uyarı basılır,
// karar yine loga yazılır ve Close 1 döner.
func TestCloseReportsUnreadableTarget(t *testing.T) {
	if isWindows() {
		t.Skip("chmod 000 Windows'ta okunamaz kılmaz")
	}
	repo, mem := closeArea(t)
	agents := filepath.Join(repo, "AGENTS.md")
	writeFile(t, agents,
		"# A\n\n<!-- ctx:index:basla -->\neski\n<!-- ctx:index:bitir -->\n")
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "commit", "-qm", "agents")
	writeFile(t, filepath.Join(mem, "facts", "yeni.md"),
		"---\ntitle: Yeni\ndescription: yeni not\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	if err := os.Chmod(agents, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(agents, 0o644)
	if _, err := os.ReadFile(agents); err == nil {
		t.Skip("root: chmod 000 dosyayı okunamaz kılmıyor")
	}
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/yeni.md"}}); code != 1 {
		t.Fatalf("refresh hatasında exit = %d, 1 olmalı: %s", code, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "harita tazelenemedi") || !strings.Contains(got, "! ") {
		t.Errorf("okuma hatası raporlanmalı: %q", got)
	}
	log := readFile(t, filepath.Join(mem, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"karar": "captured"`) {
		t.Errorf("karar loga yazılmalıydı:\n%s", log)
	}
}

// İsteğe bağlı (index_targets ile adı verilen) üretilmiş hedef eksikse close
// onu üretir ve 0 döner.
func TestCloseGeneratesOptionalMissingTarget(t *testing.T) {
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(repo, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../mem\nrole: current\nindex_targets: [MEMORY-INDEX.md]\n")
	writeFile(t, filepath.Join(mem, "facts", "yeni.md"),
		"---\ntitle: Yeni\ndescription: yeni not\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/yeni.md"}}); code != 0 {
		t.Fatalf("close exit = %d: %s", code, out.String())
	}
	text := readFile(t, filepath.Join(repo, "MEMORY-INDEX.md"))
	if !strings.Contains(text, "`yeni.md`") || !strings.Contains(text, indexStart) {
		t.Errorf("eksik üretilmiş hedef kurulmalı:\n%s", text)
	}
}

// İç dosya ve ara dizin symlink'leri kayıtlı not değildir (WalkNotes atlar).
// Hafıza KÖKÜ'nün kendisi symlink olabilir; normal not kabul edilir.
func TestCloseRejectsInternalSymlinks(t *testing.T) {
	repo, mem := closeArea(t)
	writeFile(t, filepath.Join(mem, "facts", "a.md"),
		"---\ntitle: A\ndescription: x\n---\n\ngovde\n")
	fileLink := filepath.Join(mem, "facts", "ic-link.md")
	if err := os.Symlink(filepath.Join(mem, "facts", "a.md"), fileLink); err != nil {
		t.Skipf("symlink kurulamıyor: %v", err)
	}
	dirLink := filepath.Join(mem, "ara-link")
	if err := os.Symlink(filepath.Join(mem, "facts"), dirLink); err != nil {
		t.Fatal(err)
	}
	for _, note := range []string{"facts/ic-link.md", "ara-link/a.md"} {
		e, o, _ := testEnv()
		if code := Close(e, CloseOptions{Repo: repo, Notes: []string{note}}); code != 2 {
			t.Errorf("%s reddedilmeli, exit = %d: %s", note, code, o.String())
			continue
		}
		if got := o.String(); !strings.Contains(got, "hafizada bulunmayan not(lar)") {
			t.Errorf("%s için hata satırı bekleniyordu: %q", note, got)
		}
	}
	if _, err := os.Stat(filepath.Join(mem, "sessions", "capture-log.jsonl")); err == nil {
		t.Fatal("geçersiz notlarla capture kaydı yazılmamalı")
	}
}

func TestCloseAcceptsSymlinkMemoryRoot(t *testing.T) {
	root := t.TempDir()
	memReal := filepath.Join(root, "mem-real")
	memLink := filepath.Join(root, "mem-link")
	repo := filepath.Join(root, "proj")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../mem-link\nrole: current\n")
	writeFile(t, filepath.Join(memReal, "README.md"), "# h\n")
	writeFile(t, filepath.Join(memReal, "facts", "kok.md"),
		"---\ntitle: Kök\ndescription: x\n---\n\ngovde\n")
	if err := os.Symlink(memReal, memLink); err != nil {
		t.Skipf("symlink kurulamıyor: %v", err)
	}
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/kok.md"}}); code != 0 {
		t.Fatalf("kök symlink'li hafızada not kabul edilmeli, exit = %d: %s", code, out.String())
	}
	log := readFile(t, filepath.Join(memReal, "sessions", "capture-log.jsonl"))
	if !strings.Contains(log, `"notlar": ["facts/kok.md"]`) {
		t.Errorf("kayıt:\n%s", log)
	}
}

// Aynı HEAD'de karardan sonra kirli dosya sayısı artarsa kapı yeniden açılır;
// aynı sayıda kalırsa susar.
func TestCloseCheckDirtyChange(t *testing.T) {
	env, out, _ := testEnv()
	repo, _ := closeArea(t)
	writeFile(t, filepath.Join(repo, "bir.txt"), "x\n")
	if code := Close(env, CloseOptions{Repo: repo, None: true, NoneReason: "ilk"}); code != 0 {
		t.Fatalf("kapanış exit = %d: %s", code, out.String())
	}
	e1, o1, _ := testEnv()
	if code := Close(e1, CloseOptions{Repo: repo, Check: true}); code != 0 {
		t.Errorf("aynı HEAD ve aynı kirli sayısında kontrol 0 dönmeli: %s", o1.String())
	}
	writeFile(t, filepath.Join(repo, "iki.txt"), "y\n")
	e2, o2, _ := testEnv()
	if code := Close(e2, CloseOptions{Repo: repo, Check: true}); code != 1 {
		t.Errorf("kirli sayısı artınca kontrol 1 dönmeli, %d: %s", code, o2.String())
	}
	if !strings.Contains(o2.String(), "capture karari YOK") {
		t.Errorf("uyarı metni bekleniyordu: %q", o2.String())
	}
}

func TestCloseCheckFresh(t *testing.T) {
	env, out, _ := testEnv()
	repo, _ := closeArea(t)
	// Temiz ağaç + kayıtsız: karar güncel sayılır.
	if code := Close(env, CloseOptions{Repo: repo, Check: true}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "guncel") {
		t.Errorf("çıktı %q", out.String())
	}
}

func TestWorkStateStaysInside(t *testing.T) {
	// Çatı repo değilse git araması EVE TIRMANMAMALI (2026-08-13 dersi):
	// alt repolar toplanır, üstteki kirli dosya sayılmaz.
	root := t.TempDir()
	gitOK(t, root, "init", "--quiet")
	writeFile(t, filepath.Join(root, "ev-copu.txt"), "ust kir\n")
	roof := filepath.Join(root, "cati")
	for _, ad := range []string{"a", "b"} {
		d := filepath.Join(roof, ad)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		gitOK(t, d, "init", "--quiet")
		writeFile(t, filepath.Join(d, "dosya.txt"), "x\n")
		gitOK(t, d, "add", "-A")
		gitOK(t, d, "commit", "-qm", "ilk")
		writeFile(t, filepath.Join(d, "kirli.txt"), "is\n")
	}
	// Hafıza deposu da çatının altında ve kirli: iş sayılmamalı.
	mem := filepath.Join(roof, ".memory")
	if err := os.MkdirAll(mem, 0o755); err != nil {
		t.Fatal(err)
	}
	gitOK(t, mem, "init", "--quiet")
	writeFile(t, filepath.Join(mem, "yeni-not.md"), "x\n")

	name, head, dirty := workState(roof, roof, mem)
	if name != "cati" {
		t.Errorf("repo = %q, ev dizinine tırmandı", name)
	}
	if dirty != 2 {
		t.Errorf("kirli = %d, alt repoların 2 dosyası toplanmalı (ev copu sayılmamalı)", dirty)
	}
	if !strings.Contains(head, "a@") || !strings.Contains(head, "b@") {
		t.Errorf("parmak izi alt repolardan gelmeli: %q", head)
	}
	if strings.Contains(head, ".memory@") {
		t.Errorf("hafıza deposu parmak izine girmemeli: %q", head)
	}
}

// Bekleyen ham döküm birikimi kapanışta görünür: kaç tane, en eskisi kaç günlük,
// kaç gün sonra okunmadan budanacak. Kapsama sayacı yalnız kararları sayar.
func TestPendingBacklogLine(t *testing.T) {
	mem := t.TempDir()
	dir := filepath.Join(mem, filepath.FromSlash(flushDir))
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	if line := pendingBacklogLine(mem, now); line != "" {
		t.Errorf("döküm yokken satır basılmamalı: %q", line)
	}
	for i, age := range []int{1, 5} {
		p := filepath.Join(dir, "claude-"+itoa(i)+".md")
		writeFile(t, p, "x\n")
		when := now.AddDate(0, 0, -age)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	line := pendingBacklogLine(mem, now)
	for _, want := range []string{"islenmemis ham dokum: 2", "en eskisi 5 gun", "2 gun icinde OKUNMADAN budanir"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q yok: %q", want, line)
		}
	}
}
