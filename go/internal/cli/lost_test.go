package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

func commitCode(t *testing.T, code string, when time.Time, msg string) {
	t.Helper()
	gitOK(t, code, "add", "-A")
	gitAt(t, code, when, "commit", "-qm", msg)
}

// lostSection is the layer-2 part of `ctx stale`.
func lostSection(t *testing.T, root string) string {
	t.Helper()
	out := runStale(t, StaleOptions{Repo: root})
	if i := strings.Index(out, "KAYIP SEMBOL"); i >= 0 {
		return out[i:]
	}
	if i := strings.Index(out, "kayip sembol adayi yok"); i >= 0 {
		return out[i:]
	}
	t.Fatalf("katman 2 bölümü yok:\n%s", out)
	return ""
}

// Notun andığı sembol koddan silindiyse aday; dosyaya hiç dokunulmamış olsa bile
// (yeniden adlandırma): `eski_fonk` artık hiçbir izli dosyada geçmiyor.
func TestLostSymbolDeleted(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	commitCode(t, code, t0.Add(time.Hour), "yeniden adlandi")

	out := lostSection(t, root)
	for _, want := range []string{"KAYIP SEMBOL", "facts/kesif.md", "sembol: eski_fonk"} {
		if !strings.Contains(out, want) {
			t.Errorf("çıktı %q içermiyor:\n%s", want, out)
		}
	}
	if strings.Contains(out, "facts/diger.md") {
		t.Errorf("sembolü duran not aday olmamalı:\n%s", out)
	}
	// --no-lost katman 2'yi atlar.
	if got := runStale(t, StaleOptions{Repo: root, NoLost: true}); strings.Contains(got, "KAYIP") || strings.Contains(got, "kayip sembol") {
		t.Errorf("--no-lost bölümü basmamalı:\n%s", got)
	}
}

// Sembol başka dosyaya taşındıysa kodda yaşıyordur: aday değil. `eski_fonk`
// ayrıca `eski_fonk_v2`nin parçası olarak YAŞAMAZ (bütün sözcük eşleşir).
func TestLostSymbolMovedIsFine(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "x = 1\n")
	writeFile(t, filepath.Join(code, "app", "tasindi.py"), "def eski_fonk():\n    return 1\n")
	commitCode(t, code, t0.Add(time.Hour), "tasindi")
	if out := lostSection(t, root); !strings.Contains(out, "kayip sembol adayi yok") {
		t.Errorf("başka dosyada yaşayan sembol aday olmamalı:\n%s", out)
	}

	writeFile(t, filepath.Join(code, "app", "tasindi.py"), "def eski_fonk_v2():\n    return 1\n")
	commitCode(t, code, t0.Add(2*time.Hour), "yeniden adlandi")
	if out := lostSection(t, root); !strings.Contains(out, "sembol: eski_fonk") {
		t.Errorf("`eski_fonk` yalnız `eski_fonk_v2`nin öneki: kayıp sayılmalı:\n%s", out)
	}
}

// Düz sözcük, commit hash'i, sayı, komut ve hiç var olmamış (dış sistem) ad
// hiçbir zaman aday olmaz.
func TestLostIgnoresPlainWordsHashesAndNeverExisted(t *testing.T) {
	root, _, mem, t0 := staleArea(t)
	recallNote(t, mem, "facts/gurultu.md", strings.Join([]string{
		"## Geçerli", "",
		"Düz sözcük `settings` ve `durum`; hash `aa765e7` ve `86e7321f0c`; sayı `688849` ve `2026`.",
		"Komut `docker compose exec yonetim python scripts/x.py`; ifade `a_b_c + d_e_f`.",
		"Dış sistem alanı `UserEmailAddress` kodda hiç olmadı; tek sözcük `Number()`.",
	}, "\n"))
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(time.Minute), "commit", "-qm", "gurultu")
	if out := lostSection(t, root); strings.Contains(out, "facts/gurultu.md") {
		t.Errorf("gürültü aday olmamalı:\n%s", out)
	}
}

// Satır silindiğini söylüyorsa (kaldırıldı / artık yok) ya da sonraki satır
// söylüyorsa, not silmeyi belgeliyordur: aday değil. Tarihçe ve tasks/ sayılmaz.
func TestLostIntentionalAndNonClaimSections(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "x = 1\n")
	commitCode(t, code, t0.Add(time.Hour), "eski_fonk silindi")

	recallNote(t, mem, "facts/kaldirildi.md", "## Geçerli\n\n`eski_fonk` kaldırıldı; `eski_fonk` yerine yeni yol.")
	recallNote(t, mem, "facts/sonraki-satir.md", "## Geçerli\n\nAltı bileşen: `eski_fonk` ve diğerleri\nartık repoda yoklar.")
	recallNote(t, mem, "facts/tarihce.md", "## Geçerli\n\nGüncel metin.\n\n## Tarihçe\n\n- 2026-10-01 · `eski_fonk` vardı")
	recallNote(t, mem, "tasks/plan.md", "## Geçerli\n\nYapılacak: `eski_fonk` yaz.")
	recallNote(t, mem, "facts/liste.md", "## Geçerli\n\n- artık yok\n- `eski_fonk` bir sonraki maddede")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(2*time.Hour), "commit", "-qm", "notlar")

	out := lostSection(t, root)
	for _, no := range []string{"facts/kaldirildi.md", "facts/sonraki-satir.md", "facts/tarihce.md", "tasks/plan.md"} {
		if strings.Contains(out, no) {
			t.Errorf("%s aday olmamalı:\n%s", no, out)
		}
	}
	// Liste maddeleri ayrı iddiadır: komşu madde bir maddeyi aklamaz.
	if !strings.Contains(out, "facts/liste.md") {
		t.Errorf("komşu liste maddesi aklama sayılmamalı:\n%s", out)
	}
}

// Silinmiş dosya: git geçmişi o yolun VARDI ve silindi dediği sürece aday;
// hiç izlenmemiş yol (sunucu yolu, üretilen dosya) ve modül adı (dosya adı
// `test_modul_adi.py`) aday değil.
func TestLostFiles(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "olu.py"), "y = 1\n")
	writeFile(t, filepath.Join(code, "tests", "test_modul_adi.py"), "z = 1\n")
	commitCode(t, code, t0.Add(-30*time.Minute), "olu eklendi")
	gitOK(t, code, "rm", "-q", "app/olu.py")
	commitCode(t, code, t0.Add(time.Hour), "olu silindi")

	recallNote(t, mem, "facts/dosyalar.md", "## Geçerli\n\nBetik `app/olu.py`; sunucuda `srv/hic/yoktu.py`; kilit `test_modul_adi`; var `app/kesif.py`.")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(2*time.Hour), "commit", "-qm", "dosyalar")

	out := lostSection(t, root)
	if !strings.Contains(out, "facts/dosyalar.md") || !strings.Contains(out, "silinmis dosya: app/olu.py") {
		t.Errorf("silinmiş dosya aday olmalı:\n%s", out)
	}
	for _, no := range []string{"srv/hic/yoktu.py", "test_modul_adi", "sembol:"} {
		if strings.Contains(out, no) {
			t.Errorf("%q aday olmamalı:\n%s", no, out)
		}
	}
}

// Go reposunda da geçmiş taranır: silinmiş .go sembolü KAYIP SEMBOL adayıdır
// (satır silinince de dosya silinince de).
func TestLostSymbolGoFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delete bool
	}{
		{"satir", false},
		{"dosya", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, code, mem, t0 := staleArea(t)
			goFile := filepath.Join(code, "app", "eski.go")
			writeFile(t, goFile, "package app\n\ndef go_kayip_fonk() int { return 1 }\n")
			commitCode(t, code, t0.Add(-30*time.Minute), "go eklendi")
			if tc.delete {
				gitOK(t, code, "rm", "-q", "app/eski.go")
			} else {
				writeFile(t, goFile, "package app\n\ndef yeni_fonk() int { return 1 }\n")
			}
			commitCode(t, code, t0.Add(time.Hour), "go sembolu silindi")
			recallNote(t, mem, "facts/go.md", "## Geçerli\n\n`app/eski.go` icinde `go_kayip_fonk` 1 doner.")
			gitOK(t, mem, "add", "-A")
			gitAt(t, mem, t0.Add(2*time.Hour), "commit", "-qm", "go notu")

			out := lostSection(t, root)
			for _, want := range []string{"KAYIP SEMBOL", "facts/go.md", "sembol: go_kayip_fonk"} {
				if !strings.Contains(out, want) {
					t.Errorf("çıktı %q içermiyor:\n%s", want, out)
				}
			}
		})
	}
}

// Yaygın dil uzantıları hem dosya adı hem geçmiş aramasında sayılır.
func TestLostCommonLanguageExtensions(t *testing.T) {
	for _, ext := range []string{"go", "rs", "java", "kt", "kts", "c", "h", "cc", "cpp", "hpp",
		"cs", "rb", "php", "swift", "lua", "ex", "exs", "vue", "svelte"} {
		if !lostCodeExt[ext] {
			t.Errorf("lostCodeExt[%q] eksik", ext)
		}
		found := false
		for _, p := range lostHistoryPaths {
			if p == "*."+ext {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("lostHistoryPaths *.%s eksik", ext)
		}
	}
}

// Repo içindeki dış dosyaya symlink token'ı present yapmaz: dışarıdaki kod
// bu repoda yaşıyor sayılmaz.
func TestPresentTokensSkipsSymlink(t *testing.T) {
	root := t.TempDir()
	code := filepath.Join(root, "srv")
	gitOK(t, root, "init", "--quiet", "srv")
	outside := filepath.Join(t.TempDir(), "dis.py")
	writeFile(t, outside, "dis_symbol_adi = 1\n")
	writeFile(t, filepath.Join(code, "app.py"), "x = 1\n")
	if err := os.Symlink(outside, filepath.Join(code, "link.py")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	gitOK(t, code, "add", "-A")
	gitAt(t, code, time.Now().Add(-time.Hour), "commit", "-qm", "ilk")

	present := presentTokens([]codeRepo{{name: "srv", dir: code}}, map[string]bool{"dis_symbol_adi": true})
	if present["dis_symbol_adi"] {
		t.Error("symlink hedefindeki token present sayılmamalı")
	}
}

// Ara dizin dışarıya symlink ise Lstat son bileşeni regular görse bile dış
// dosyadaki token present sayılmamalı.
func TestPresentTokensSkipsSymlinkedIntermediateDir(t *testing.T) {
	root := t.TempDir()
	code := filepath.Join(root, "srv")
	gitOK(t, root, "init", "--quiet", "srv")
	writeFile(t, filepath.Join(code, "ara", "file.py"), "ic_symbol_adi = 1\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, time.Now().Add(-time.Hour), "commit", "-qm", "ilk")

	outside := filepath.Join(t.TempDir(), "dis")
	writeFile(t, filepath.Join(outside, "file.py"), "dis_symbol_adi = 1\n")
	if err := os.RemoveAll(filepath.Join(code, "ara")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(code, "ara")); err != nil {
		t.Skipf("symlink: %v", err)
	}

	present := presentTokens([]codeRepo{{name: "srv", dir: code}},
		map[string]bool{"dis_symbol_adi": true, "ic_symbol_adi": true})
	if present["dis_symbol_adi"] {
		t.Error("symlink ara dizindeki dis dosyanin token'i present sayilmamali")
	}
}

// Git yokken LostSymbols da sessiz kalmaz.
func TestLostMissingGitIsError(t *testing.T) {
	root, _, _, _ := staleArea(t)
	t.Setenv("PATH", t.TempDir())
	ctx, err := store.LoadContext(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LostSymbols(ctx, root); err == nil || !strings.Contains(err.Error(), "git bulunamadi") {
		t.Fatalf("git yokken LostSymbols hata vermeli, err = %v", err)
	}
}

// ctx close kararsız halde kayıp sembolü kısa özetle gösterir; çıkış kodu değişmez.
func TestCloseShowsLostSymbols(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	commitCode(t, code, t0.Add(time.Hour), "yeniden adlandi")

	env, out, _ := testEnv()
	if c := Close(env, CloseOptions{Repo: root}); c != 1 {
		t.Fatalf("kararsız close exit = %d, 1 olmalı", c)
	}
	if got := out.String(); !strings.Contains(got, "KAYIP SEMBOL") || !strings.Contains(got, "eski_fonk") {
		t.Errorf("close kayıp sembolü göstermeli:\n%s", got)
	}
}

// Çıkarım birimi: yalnız tek tanımlayıcı zincirleri, kod görünümlü, 5+ karakter.
func TestLostCandidatesExtraction(t *testing.T) {
	body := strings.Join([]string{
		"`_grup_oku` `FIRMA_SORUN_GECIS` `lastSyncedAt` `Sinif.yontem_adi()` `fn_kisa(a, b)`",
		"`tests/test_x.py::test_bir_sey` `::test_iki_sey` `app/servis.py:12`",
		"`abc` `Ab` `durum` `sistem` `x_y` `aa765e7` `GET /api/beton` `a.b + c_d_e` `legacy:config.py:62-64`",
	}, "\n")
	syms, files := lostCandidates(body)
	var got []string
	for s := range syms {
		got = append(got, s)
	}
	sort.Strings(got)
	want := []string{"FIRMA_SORUN_GECIS", "_grup_oku", "fn_kisa", "lastSyncedAt", "test_bir_sey", "test_iki_sey", "yontem_adi"}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("semboller = %v, istenen %v", got, want)
	}
	if strings.Join(files, ",") != "tests/test_x.py,app/servis.py" {
		t.Errorf("dosyalar = %v", files)
	}
}

// Çatı reposundaki izli dosya (AGENTS.md) var sayılır — `ctx close` hafızanın
// İÇİNDEN koşsa da. Önceden toplevel hafızanın kendisi çıkıp atlanıyor, çatı hiç
// görülmüyordu; alt repodan silinmiş AGENTS.md "silinmiş dosya" sanılıyordu.
func TestLostFileUmbrellaSeenFromInsideMemory(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "AGENTS.md"), "eski\n")
	commitCode(t, code, t0.Add(-30*time.Minute), "agents eklendi")
	gitOK(t, code, "rm", "-q", "AGENTS.md")
	commitCode(t, code, t0.Add(time.Hour), "agents cati'ya tasindi")

	gitOK(t, root, "init", "--quiet")
	writeFile(t, filepath.Join(root, "AGENTS.md"), "cati\n")
	gitOK(t, root, "add", "AGENTS.md")
	gitAt(t, root, t0.Add(time.Hour), "commit", "-qm", "cati")

	recallNote(t, mem, "facts/kural.md", "## Geçerli\n\nKural `AGENTS.md` dosyasinda.")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(2*time.Hour), "commit", "-qm", "kural")

	out := lostSection(t, mem)
	if strings.Contains(out, "facts/kural.md") {
		t.Errorf("çatıda izli AGENTS.md silinmiş sayılmamalı:\n%s", out)
	}
}
