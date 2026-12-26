package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// Harita: üretici TEK (IndexBody), tüketici çok (hook + dosya bloğu).
// Blok notun kendisi değildir — satır başına "ne var, nerede".

func indexArea(t *testing.T) (store.Context, string) {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	mem := filepath.Join(root, "mem")
	writeFile(t, filepath.Join(proj, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../mem\nrole: current\n")
	writeFile(t, filepath.Join(proj, "AGENTS.md"),
		"# A\n\n<!-- ctx:index:basla -->\neski\n<!-- ctx:index:bitir -->\n")
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "x\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "x\n")
	writeFile(t, filepath.Join(mem, "facts", "a.md"),
		"---\ntitle: A notu\ndescription: A aciklama\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	ctx, err := store.LoadContext(proj)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, proj
}

func TestIndexBodyMap(t *testing.T) {
	ctx, _ := indexArea(t)
	body, err := IndexBody(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Hafıza haritası", "1 not", "**facts/**", "`a.md`", "A aciklama"} {
		if !strings.Contains(body, want) {
			t.Errorf("harita %q içermiyor:\n%s", want, body)
		}
	}
}

func TestIndexBodyBudgetShrinks(t *testing.T) {
	ctx, _ := indexArea(t)
	full, err := IndexBody(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	// Bütçe en kısa biçimden bile küçükse not düşmez, yüksek sesle söyler.
	short, err := IndexBodyBudgeted(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(short)) <= 10 {
		t.Errorf("tavan notu da bütçenin parçası, 10 karaktere sığamaz: %q", short)
	}
	if !strings.Contains(short, "korpus bolunmeli") {
		t.Errorf("tavan aşımı açıkça yazılmalı:\n%s", short)
	}
	if len([]rune(short)) >= len([]rune(full))+500 {
		t.Errorf("kısaltma anlamsız büyümüş")
	}
}

func TestIndexWriteAndCheck(t *testing.T) {
	_, proj := indexArea(t)
	env, out, _ := testEnv()
	if code := Index(env, IndexOptions{Repo: proj, Write: true}); code != 0 {
		t.Fatalf("yazma exit = %d: %s", code, out.String())
	}
	after := readFile(t, filepath.Join(proj, "AGENTS.md"))
	if !strings.Contains(after, "`a.md`") || strings.Contains(after, "\neski\n") {
		t.Errorf("blok tazelenmedi:\n%s", after)
	}

	// İkinci koşum güncel der…
	env2, _, _ := testEnv()
	if code := Index(env2, IndexOptions{Repo: proj, Check: true}); code != 0 {
		t.Errorf("güncel blokta kontrol 0 dönmeli")
	}
	// …açıklama değişince bayat.
	mem := filepath.Join(proj, "..", "mem")
	writeFile(t, filepath.Join(mem, "facts", "a.md"),
		"---\ntitle: A notu\ndescription: YENI aciklama\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	env3, out3, _ := testEnv()
	if code := Index(env3, IndexOptions{Repo: proj, Check: true}); code != 1 {
		t.Errorf("bayat blokta kontrol 1 dönmeli, %d: %s", code, out3.String())
	}
}

func TestReplaceBlockKeepsEndings(t *testing.T) {
	crlf := "a\r\n<!-- ctx:index:basla -->\r\neski\r\n<!-- ctx:index:bitir -->\r\nb\r\n"
	updated, ok := replaceBlock(crlf, "yeni")
	if !ok {
		t.Fatal("işaretler bulunamadı")
	}
	if !strings.Contains(updated, "\r\n") || strings.Contains(updated, "\n\n") {
		t.Errorf("satır sonu korunmalı: %q", updated)
	}
	if _, ok := replaceBlock("işaretsiz metin", "yeni"); ok {
		t.Error("işaretsiz dosyada false dönmeli")
	}
}

// Bileşen süzgeci: yalnız harita daralır, yalnız istenince, ve daraldığı söylenir.
func TestIndexComponentsFilter(t *testing.T) {
	ctx, proj := indexArea(t)
	mem := ctx.MemoryPath
	note := func(name, components string) {
		writeFile(t, filepath.Join(mem, "pitfalls", name),
			"---\ntitle: "+name+"\ndescription: d\ncomponents: "+components+"\nupdated: 2026-08-13\n---\n\ngovde\n")
	}
	note("sunucu.md", "[server]")
	note("istemci.md", "[client]")
	note("ikisi.md", "[server, client]")

	manifest := "version: 1\nproject: p\nmemory_path: ../mem\nrole: current\ncomponents: [client]\n"
	writeFile(t, filepath.Join(proj, "context.yaml"), manifest)
	ctx, _ = store.LoadContext(proj)
	off, err := IndexBody(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(off, "`sunucu.md`") || strings.Contains(off, "bileşen:") {
		t.Errorf("index_components yokken harita daralmamalı:\n%s", off)
	}

	writeFile(t, filepath.Join(proj, "context.yaml"), manifest+"index_components: true\n")
	ctx, _ = store.LoadContext(proj)
	on, err := IndexBody(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"`istemci.md`", "`ikisi.md`", "`a.md`", "bileşen: client", "3 not",
		"Başka bileşenlerin 1 notu"} {
		if !strings.Contains(on, want) {
			t.Errorf("süzülmüş harita %q içermiyor:\n%s", want, on)
		}
	}
	if strings.Contains(on, "`sunucu.md`") {
		t.Errorf("başka bileşenin notu haritada olmamalı:\n%s", on)
	}

	all, err := IndexBody(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "`sunucu.md`") {
		t.Errorf("--all süzgeci kaldırmalı:\n%s", all)
	}
}

// Açıkça adı verilen hedef üretilmiş dosyadır: yoksa --write onu kurar, --check
// yalnız söyler. Varsayılan AGENTS.md asla sıfırdan üretilmez.
func TestIndexGeneratesMissingTarget(t *testing.T) {
	_, proj := indexArea(t)
	writeFile(t, filepath.Join(proj, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ../mem\nrole: current\nindex_targets: [MEMORY-INDEX.md]\n")
	target := filepath.Join(proj, "MEMORY-INDEX.md")

	env, out, _ := testEnv()
	if code := Index(env, IndexOptions{Repo: proj, Check: true}); code != 1 {
		t.Errorf("eksik hedefte kontrol 1 dönmeli, %d: %s", code, out.String())
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("--check dosya yazmamalı")
	}

	env2, out2, _ := testEnv()
	if code := Index(env2, IndexOptions{Repo: proj, Write: true}); code != 0 {
		t.Fatalf("yazma exit = %d: %s", code, out2.String())
	}
	text := readFile(t, target)
	for _, want := range []string{indexStart, indexEnd, "`a.md`", "ELLE DÜZENLEME"} {
		if !strings.Contains(text, want) {
			t.Errorf("üretilen dosya %q içermiyor:\n%s", want, text)
		}
	}
	env3, out3, _ := testEnv()
	if code := Index(env3, IndexOptions{Repo: proj, Check: true}); code != 0 {
		t.Errorf("üretimden sonra kontrol 0 dönmeli: %s", out3.String())
	}

	// ctx close da aynı dosyayı kurar: taze klonda ilk yeni not haritayı getirir.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	ctx, err := store.LoadContext(proj)
	if err != nil {
		t.Fatal(err)
	}
	env4, _, _ := testEnv()
	refreshIndex(env4, ctx)
	if _, err := os.Stat(target); err != nil {
		t.Errorf("close tazelemesi eksik üretilmiş hedefi kurmalı: %v", err)
	}
}

// noTempLeftovers: atomik yazım geçici dosya artığı bırakmamalı.
func noTempLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ctx-idx-") {
			t.Errorf("geçici dosya artığı kaldı: %s", e.Name())
		}
	}
}

// Atomik yazım: mevcut dosyanın izinleri korunur, eşzamanlı iki yazıcıdan biri
// bütün olarak kalır, geçici dosya artığı bırakılmaz.
func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "AGENTS.md")
	writeFile(t, path, "eski\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("yeni\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "yeni\n" {
		t.Errorf("içerik = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); !isWindows() && perm != 0o600 { // Windows: yalnız salt-okunur biti
		t.Errorf("mevcut dosya izni korunmalı, %v", perm)
	}

	fresh := filepath.Join(dir, "yeni-dosya.md")
	if err := writeFileAtomic(fresh, []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(fresh); err != nil {
		t.Errorf("yeni dosya yazılmalı: %v", err)
	} else if info.Mode().Perm()&0o600 != 0o600 || info.Mode().Perm()&0o111 != 0 {
		t.Errorf("yeni dosya sahibi okur/yazar olmalı ve çalıştırılabilir olmamalı: %v", info.Mode().Perm())
	}
	noTempLeftovers(t, dir)

	// Eşzamanlı iki yazıcı: sonuç iki yükte birinden BÜTÜN olarak gelmeli.
	bigA := []byte(strings.Repeat("A", 64*1024))
	bigB := []byte(strings.Repeat("B", 64*1024))
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, payload := range [][]byte{bigA, bigB} {
		wg.Add(1)
		go func(data []byte) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				err := writeFileAtomic(path, data)
				if isWindows() && errors.Is(err, os.ErrPermission) {
					continue // Windows yarışı kaybedeni reddeder; ölçülen yarım yazım
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}(payload)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("eşzamanlı yazım hatası: %v", err)
	}
	if got := readFile(t, path); got != string(bigA) && got != string(bigB) {
		t.Errorf("dosya yarım/karışık kaldı (%d bayt)", len(got))
	}
	noTempLeftovers(t, dir)

	// Hedef dizin olduğunda yazım başarısız olur: mevcut dizin korunur, geçici
	// dosya silinir.
	target := filepath.Join(dir, "hedef-dizin")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(target, []byte("x")); err == nil {
		t.Error("dizin hedefine yazım hata vermeli")
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Errorf("mevcut dizin korunmalı: %v", err)
	}
	noTempLeftovers(t, dir)
}

// Tüketici bloğu tazelenirken dosyanın mevcut izni korunur (atomik yazım).
func TestIndexWriteKeepsMode(t *testing.T) {
	_, proj := indexArea(t)
	agents := filepath.Join(proj, "AGENTS.md")
	if err := os.Chmod(agents, 0o600); err != nil {
		t.Fatal(err)
	}
	env, out, _ := testEnv()
	if code := Index(env, IndexOptions{Repo: proj, Write: true}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	info, err := os.Stat(agents)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); !isWindows() && perm != 0o600 { // Windows: yalnız salt-okunur biti
		t.Errorf("AGENTS.md izni korunmalı, %v", perm)
	}
	noTempLeftovers(t, proj)
}

// Symlink hedefte atomik yazım symlink'i koparmaz: link yerinde kalır, gerçek
// dosya güncellenir.
func TestIndexWriteThroughSymlinkTarget(t *testing.T) {
	_, proj := indexArea(t)
	agents := filepath.Join(proj, "AGENTS.md")
	real := filepath.Join(t.TempDir(), "gercek-AGENTS.md")
	writeFile(t, real, readFile(t, agents))
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, agents); err != nil {
		t.Skipf("symlink kurulamıyor: %v", err)
	}
	env, out, _ := testEnv()
	if code := Index(env, IndexOptions{Repo: proj, Write: true}); code != 0 {
		t.Fatalf("exit = %d: %s", code, out.String())
	}
	info, err := os.Lstat(agents)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("AGENTS.md symlink'i korunmalı (normal dosyaya dönüştü)")
	}
	if got := readFile(t, real); !strings.Contains(got, "`a.md`") || strings.Contains(got, "\neski\n") {
		t.Errorf("symlink hedefi güncellenmedi:\n%s", got)
	}
	noTempLeftovers(t, proj)
	noTempLeftovers(t, filepath.Dir(real))
	noTempLeftovers(t, filepath.Dir(agents))
}

// Kırık symlink hedef olarak sessizce ezilmez: yazım hata verir, link kalır.
func TestWriteFileAtomicBrokenSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(filepath.Join(dir, "olmayan.md"), link); err != nil {
		t.Skipf("symlink kurulamıyor: %v", err)
	}
	if err := writeFileAtomic(link, []byte("yeni\n")); err == nil {
		t.Fatal("kırık symlink'e yazım hata vermeli")
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("kırık symlink korunmalı")
	}
	noTempLeftovers(t, dir)
}

// Okunamayan not index --check'i "guncel" saymamalı: hata görünür, 1 döner.
func TestIndexReportsCorpusError(t *testing.T) {
	ctx, proj := indexArea(t)
	note := filepath.Join(ctx.MemoryPath, "facts", "a.md")
	if err := os.Chmod(note, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(note, 0o644) })
	if _, err := os.ReadFile(note); err == nil {
		t.Skip("root: chmod 000 dosyayı okunamaz kılmıyor")
	}
	for _, opts := range []IndexOptions{
		{Repo: proj, Check: true},
		{Repo: proj, Write: true},
	} {
		env, out, _ := testEnv()
		if code := Index(env, opts); code != 1 {
			t.Errorf("bozuk korpusta exit = %d, 1 olmali: %s", code, out.String())
		}
		if got := out.String(); !strings.Contains(got, "✗ ") || !strings.Contains(got, " · ") {
			t.Errorf("hata satırı görünmeli: %q", got)
		}
	}
}

// Bütçe kademeleri korpusu bir kez okur: dört kademe = tek LoadNotes.
func TestIndexBodyBudgetedLoadsOnce(t *testing.T) {
	ctx, proj := indexArea(t)
	for i := 0; i < 20; i++ {
		recallNote(t, ctx.MemoryPath, "facts/uzun-"+itoa(i)+".md", "govde")
	}
	ctx, _ = store.LoadContext(proj)
	orig := loadNotes
	calls := 0
	loadNotes = func(memory string) ([]store.Note, error) {
		calls++
		return orig(memory)
	}
	t.Cleanup(func() { loadNotes = orig })
	body, err := IndexBodyBudgeted(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("korpus %d kez okundu, 1 olmali (bütçe kademeleri aynı dilimi kullanmalı)", calls)
	}
	if !strings.Contains(body, "korpus bolunmeli") {
		t.Errorf("en kısa kademe bile tavanı aşıyor notu bekleniyordu:\n%s", body)
	}
}

func TestIndexDoesNotGenerateDefaultAgents(t *testing.T) {
	_, proj := indexArea(t)
	agents := filepath.Join(proj, "AGENTS.md")
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	env, out, _ := testEnv()
	if code := Index(env, IndexOptions{Repo: proj, Write: true}); code != 1 {
		t.Errorf("varsayılan hedef yoksa 1 dönmeli, %d: %s", code, out.String())
	}
	if _, err := os.Stat(agents); err == nil {
		t.Error("router'sız AGENTS.md üretilmemeli")
	}
}

// Tüketici manifesti os.Stat ile erişilemiyorsa (eksik değil) sessizce
// atlanmaz: problem satırı `! <manifest>: <err>` olur ve Index/Close bunu
// başarısızlık sayar.
func TestConsumerManifestsReportsStatErrors(t *testing.T) {
	if isWindows() {
		t.Skip("chmod 000 Windows'ta okunamaz kılmaz")
	}
	ctx, proj := indexArea(t)
	gizli := filepath.Join(filepath.Dir(proj), "gizli")
	manifest := filepath.Join(gizli, "context.yaml")
	writeFile(t, manifest, "version: 1\nproject: g\nmemory_path: ../mem\nrole: current\n")
	writeFile(t, filepath.Join(ctx.MemoryPath, "ctx.yaml"), "consumers: [../gizli]\n")
	if err := os.Chmod(gizli, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(gizli, 0o755)
	if _, err := os.Stat(manifest); err == nil {
		t.Skip("root: chmod 000 dizini okunamaz kılmıyor")
	}

	manifests, problems := consumerManifests(ctx)
	if len(manifests) != 1 || manifests[0] != ctx.ManifestPath {
		t.Errorf("mevcut manifest listede olmalı, alınan: %v", manifests)
	}
	if len(problems) != 1 {
		t.Fatalf("tek problem satırı beklenir, alınan: %v", problems)
	}
	wantPrefix := "! " + manifest + ": "
	if !strings.HasPrefix(problems[0], wantPrefix) {
		t.Errorf("problem satırı %q, %q ile başlamalı", problems[0], wantPrefix)
	}
}

func TestIndexReportsConsumerManifestStatError(t *testing.T) {
	if isWindows() {
		t.Skip("chmod 000 Windows'ta okunamaz kılmaz")
	}
	ctx, proj := indexArea(t)
	// Önce mevcut hedefi güncel hale getir ki Index yalnız manifest hatasıyla
	// başarısız olsun.
	env0, out0, _ := testEnv()
	if code := Index(env0, IndexOptions{Repo: proj, Write: true}); code != 0 {
		t.Fatalf("başlangıç yazımı exit = %d: %s", code, out0.String())
	}
	gizli := filepath.Join(filepath.Dir(proj), "gizli")
	manifest := filepath.Join(gizli, "context.yaml")
	writeFile(t, manifest, "version: 1\nproject: g\nmemory_path: ../mem\nrole: current\n")
	writeFile(t, filepath.Join(ctx.MemoryPath, "ctx.yaml"), "consumers: [../gizli]\n")
	if err := os.Chmod(gizli, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(gizli, 0o755)
	if _, err := os.Stat(manifest); err == nil {
		t.Skip("root: chmod 000 dizini okunamaz kılmıyor")
	}
	for _, opts := range []IndexOptions{
		{Repo: proj, Check: true},
		{Repo: proj, Write: true},
	} {
		env, out, _ := testEnv()
		if code := Index(env, opts); code != 1 {
			t.Errorf("manifest stat hatasında exit = %d, 1 olmalı: %s", code, out.String())
		}
		if got := out.String(); !strings.Contains(got, "! "+manifest+": ") {
			t.Errorf("problem satırı görünmeli: %q", got)
		}
	}
}

func TestCloseReportsConsumerManifestStatError(t *testing.T) {
	if isWindows() {
		t.Skip("chmod 000 Windows'ta okunamaz kılmaz")
	}
	repo, mem := closeArea(t)
	gizli := filepath.Join(filepath.Dir(mem), "gizli")
	manifest := filepath.Join(gizli, "context.yaml")
	writeFile(t, manifest, "version: 1\nproject: g\nmemory_path: ../mem\nrole: current\n")
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "consumers: [../gizli]\n")
	writeFile(t, filepath.Join(mem, "facts", "yeni.md"),
		"---\ntitle: Yeni\ndescription: yeni not\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	if err := os.Chmod(gizli, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(gizli, 0o755)
	if _, err := os.Stat(manifest); err == nil {
		t.Skip("root: chmod 000 dizini okunamaz kılmıyor")
	}
	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: repo, Notes: []string{"facts/yeni.md"}}); code != 1 {
		t.Fatalf("manifest stat hatasında close exit = %d, 1 olmalı: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "! "+manifest+": ") {
		t.Errorf("problem satırı görünmeli: %q", got)
	}
}
