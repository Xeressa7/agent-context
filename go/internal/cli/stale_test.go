package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// gitAt runs git with a fixed author/committer date: staleness is a comparison
// of commit times, and commits made in the same second are not ordered.
func gitAt(t *testing.T, dir string, when time.Time, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	stamp := when.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, errOut.String())
	}
}

// staleArea: an umbrella (not a repo) holding one code repo and the memory
// repo, like yapit. The note is committed at t0; code changes come after.
func staleArea(t *testing.T) (root, code, mem string, t0 time.Time) {
	t.Helper()
	root = t.TempDir()
	code = filepath.Join(root, "srv")
	mem = filepath.Join(root, ".memory")
	writeFile(t, filepath.Join(root, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ./.memory\nrole: current\n")
	t0 = time.Now().Add(-48 * time.Hour).Truncate(time.Second)

	gitOK(t, root, "init", "--quiet", "srv")
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def eski_fonk():\n    return 1\n")
	writeFile(t, filepath.Join(code, "app", "diger.py"), "x = 1\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(-time.Hour), "commit", "-qm", "ilk")

	gitOK(t, root, "init", "--quiet", ".memory")
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	recallNote(t, mem, "facts/kesif.md", "## Geçerli\n\n`app/kesif.py` icinde `eski_fonk` 1 doner.")
	recallNote(t, mem, "facts/diger.md", "## Geçerli\n\n`app/diger.py` sabiti.")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0, "commit", "-qm", "notlar")
	return root, code, mem, t0
}

func runStale(t *testing.T, opts StaleOptions) string {
	t.Helper()
	env, out, _ := testEnv()
	if code := Stale(env, opts); code != 0 {
		t.Fatalf("stale exit = %d (rapor her zaman 0): %s", code, out.String())
	}
	return out.String()
}

// Notun andığı sembol silinen satırdaysa güçlü; yalnız dosya değiştiyse zayıf
// ve varsayılan çıktıda gizli; nottan önceki commit hiç sayılmaz.
func TestStaleStrongAndWeak(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(time.Hour), "commit", "-qm", "kesif degisti")
	writeFile(t, filepath.Join(code, "app", "diger.py"), "x = 1\ny = 2\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(2*time.Hour), "commit", "-qm", "diger eklendi")

	out := runStale(t, StaleOptions{Repo: root, All: true})
	for _, want := range []string{"1 guclu, 1 zayif", "facts/kesif.md", "srv/app/kesif.py", "degisen: eski_fonk"} {
		if !strings.Contains(out, want) {
			t.Errorf("çıktı %q içermiyor:\n%s", want, out)
		}
	}
	if strings.Contains(out, "facts/diger.md") {
		t.Errorf("zayıf aday varsayılanda gizli olmalı:\n%s", out)
	}
	weak := runStale(t, StaleOptions{Repo: root, All: true, Weak: true})
	if !strings.Contains(weak, "facts/diger.md") || !strings.Contains(weak, "zayif)") {
		t.Errorf("--weak zayıf adayı göstermeli:\n%s", weak)
	}
}

// Not koddan SONRA güncellendiyse aday değildir; pencere dışındaki commit de.
func TestStaleNoteNewerAndWindow(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(time.Hour), "commit", "-qm", "kesif degisti")

	since := t0.Add(2 * time.Hour).Format("2006-01-02T15:04")
	if out := runStale(t, StaleOptions{Repo: root, Since: since}); !strings.Contains(out, "bayat aday yok") {
		t.Errorf("pencere öncesi commit sayılmamalı:\n%s", out)
	}

	recallNote(t, mem, "facts/kesif.md", "## Geçerli\n\n`app/kesif.py` icinde `yeni_fonk` 2 doner.")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(3*time.Hour), "commit", "-qm", "not tazelendi")
	if out := runStale(t, StaleOptions{Repo: root, All: true}); strings.Contains(out, "facts/kesif.md") {
		t.Errorf("koddan yeni not aday olmamalı:\n%s", out)
	}
}

// Commitlenmemiş not düzenlemesi "şu an güncelleniyor" sayılır.
func TestStaleDirtyNoteIsFresh(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(time.Hour), "commit", "-qm", "kesif degisti")
	recallNote(t, mem, "facts/kesif.md", "## Geçerli\n\n`app/kesif.py` duzeltiliyor; `eski_fonk` gitti.")
	if out := runStale(t, StaleOptions{Repo: root, All: true}); strings.Contains(out, "facts/kesif.md") {
		t.Errorf("kirli not aday olmamalı:\n%s", out)
	}
}

// Çok notun andığı sembol ayırt edici değildir: dört not `ortak_id` derse,
// onu silen commit hiçbirini güçlü yapmaz.
func TestStaleCommonSymbolIsWeak(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def eski_fonk():\n    ortak_id = 1\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(-30*time.Minute), "commit", "-qm", "ortak")
	for _, n := range []string{"a", "b", "c", "d"} {
		recallNote(t, mem, "facts/"+n+".md", "## Geçerli\n\n`app/kesif.py` `ortak_id` taşır.")
	}
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0, "commit", "-qm", "ortak notlar")
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def eski_fonk():\n    baska = 1\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(time.Hour), "commit", "-qm", "ortak gitti")

	out := runStale(t, StaleOptions{Repo: root, All: true})
	if !strings.Contains(out, "guclu bayat aday yok") {
		t.Errorf("ortak sembol güçlü saymamalı:\n%s", out)
	}
}

// Nottan sonra silinen ya da yeniden adlandırılan dosya güncel ls-files'ta
// yoktur; katman 1 yine de eski yolu çözer.
func TestStaleDeletedAndRenamedFileAfterNote(t *testing.T) {
	t.Run("silindi", func(t *testing.T) {
		root, code, mem, t0 := staleArea(t)
		writeFile(t, filepath.Join(code, "app", "silinen.py"), "y = 1\n")
		commitCode(t, code, t0.Add(-30*time.Minute), "silinen eklendi")
		recallNote(t, mem, "facts/silinen.md", "## Geçerli\n\n`app/silinen.py` kullanılır.")
		gitOK(t, mem, "add", "-A")
		gitAt(t, mem, t0.Add(30*time.Minute), "commit", "-qm", "silinen notu")
		gitOK(t, code, "rm", "-q", "app/silinen.py")
		commitCode(t, code, t0.Add(time.Hour), "silinen silindi")

		out := runStale(t, StaleOptions{Repo: root, All: true, Weak: true})
		for _, want := range []string{"facts/silinen.md", "srv/app/silinen.py", "silinen silindi"} {
			if !strings.Contains(out, want) {
				t.Errorf("çıktı %q içermiyor:\n%s", want, out)
			}
		}
	})
	t.Run("yeniden adlandirildi", func(t *testing.T) {
		root, code, mem, t0 := staleArea(t)
		writeFile(t, filepath.Join(code, "app", "eski_ad.py"), "y = 1\n")
		commitCode(t, code, t0.Add(-30*time.Minute), "eski_ad eklendi")
		recallNote(t, mem, "facts/rename.md", "## Geçerli\n\n`app/eski_ad.py` kullanılır.")
		gitOK(t, mem, "add", "-A")
		gitAt(t, mem, t0.Add(30*time.Minute), "commit", "-qm", "rename notu")
		gitOK(t, code, "mv", "app/eski_ad.py", "app/yeni_ad.py")
		commitCode(t, code, t0.Add(time.Hour), "eski_ad yeniden adlandirildi")

		out := runStale(t, StaleOptions{Repo: root, All: true, Weak: true})
		for _, want := range []string{"facts/rename.md", "srv/app/eski_ad.py", "eski_ad yeniden adlandirildi"} {
			if !strings.Contains(out, want) {
				t.Errorf("çıktı %q içermiyor:\n%s", want, out)
			}
		}
	})
}

// Yan dalda nottan ESKİ olan commit nottan sonra merge edilirse değişiklik
// görünür: tarih merge zamanı, dosya merge commit'inin diff'inden gelir.
func TestStaleMergeCommitAfterNote(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	br := gitOK(t, code, "rev-parse", "--abbrev-ref", "HEAD")
	gitOK(t, code, "checkout", "-q", "-b", "yan")
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	commitCode(t, code, t0.Add(-30*time.Minute), "yan dal degisikligi")
	gitOK(t, code, "checkout", "-q", br)
	mergeAt := t0.Add(time.Hour)
	gitAt(t, code, mergeAt, "merge", "--no-ff", "-q", "yan", "-m", "yan dal birlesti")

	out := runStale(t, StaleOptions{Repo: root, All: true})
	for _, want := range []string{"facts/kesif.md", "srv/app/kesif.py", "yan dal birlesti",
		mergeAt.Format("2006-01-02 15:04")} {
		if !strings.Contains(out, want) {
			t.Errorf("çıktı %q içermiyor:\n%s", want, out)
		}
	}
}

// Güncel ls-files'ta tek `x.go` varsa, geçmişte silinmiş `other/x.go`
// birleşim kümesinde çakışıp adayı gizlememeli.
func TestStaleCurrentFileWinsOverDeletedNamesake(t *testing.T) {
	root, code, mem, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "other", "x.go"), "package x\n")
	writeFile(t, filepath.Join(code, "app", "x.go"), "package x\n")
	commitCode(t, code, t0.Add(-30*time.Minute), "x eklendi")
	recallNote(t, mem, "facts/x.md", "## Geçerli\n\n`x.go` sabiti.")
	gitOK(t, mem, "add", "-A")
	gitAt(t, mem, t0.Add(30*time.Minute), "commit", "-qm", "x notu")
	gitOK(t, code, "rm", "-q", "other/x.go")
	writeFile(t, filepath.Join(code, "app", "x.go"), "package x\n\nvar y = 2\n")
	commitCode(t, code, t0.Add(time.Hour), "x degisti, other silindi")

	out := runStale(t, StaleOptions{Repo: root, All: true, Weak: true})
	if !strings.Contains(out, "facts/x.md") || !strings.Contains(out, "srv/app/x.go") {
		t.Errorf("güncel x.go çözülmeli:\n%s", out)
	}
	if strings.Contains(out, "srv/other/x.go") {
		t.Errorf("silinmiş other/x.go aday gösterilmemeli:\n%s", out)
	}
}

// Bozuk .git girdisi olan aday sessizce "aday yok" olmamalı: HATA + çıkış 2.
func TestStaleBrokenGitDirIsError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ./.memory\nrole: current\n")
	writeFile(t, filepath.Join(root, ".memory", "README.md"), "# h\n")
	writeFile(t, filepath.Join(root, "bozuk", ".git"), "gitdir: /yok\n")
	writeFile(t, filepath.Join(root, "bozuk", "x.go"), "package x\n")

	env, out, _ := testEnv()
	if code := Stale(env, StaleOptions{Repo: root, NoLost: true}); code != 2 {
		t.Fatalf("bozuk .git ile stale exit = %d, 2 olmali: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "HATA:") || !strings.Contains(got, "git deposu okunamadi") {
		t.Errorf("bozuk depo net hata basmali:\n%s", got)
	}
	ctx, err := store.LoadContext(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LostSymbols(ctx, root); err == nil || !strings.Contains(err.Error(), "git deposu okunamadi") {
		t.Errorf("LostSymbols da hata yaymali, err = %v", err)
	}
}

// bareArea: manifest + memory, hiç kod deposu yok.
func bareArea(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ./.memory\nrole: current\n")
	writeFile(t, filepath.Join(root, ".memory", "README.md"), "# h\n")
	return root
}

// Gerçekten kod deposu olmayan düz dizinde sessiz "aday yok" korunur.
func TestStalePlainDirHasNoCandidates(t *testing.T) {
	root := bareArea(t)
	out := runStale(t, StaleOptions{Repo: root})
	if !strings.Contains(out, "bayat aday yok") || !strings.Contains(out, "kayip sembol adayi yok") {
		t.Errorf("düz dizin boş rapor vermeli:\n%s", out)
	}
}

// Git yokken kontrol yapılamadığı saklanmaz: net HATA ve çıkış 2.
func TestStaleMissingGitIsError(t *testing.T) {
	root, _, _, _ := staleArea(t)
	t.Setenv("PATH", t.TempDir()) // git yok
	env, out, _ := testEnv()
	if code := Stale(env, StaleOptions{Repo: root, All: true}); code != 2 {
		t.Fatalf("git yokken stale exit = %d, 2 olmali: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "HATA:") || !strings.Contains(got, "git bulunamadi") {
		t.Errorf("git yokken net hata basilmali:\n%s", got)
	}
}

// Dizin bir git deposu içinde ama sınır içinde kod deposu yok: sessiz
// "aday yok" yerine kontrol yapılamadı hatası.
func TestStaleInsideGitButNoCodeRepoIsError(t *testing.T) {
	outer := t.TempDir()
	gitOK(t, outer, "init", "--quiet")
	root := filepath.Join(outer, "proj")
	writeFile(t, filepath.Join(root, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: ./.memory\nrole: current\n")
	writeFile(t, filepath.Join(root, ".memory", "README.md"), "# h\n")

	env, out, _ := testEnv()
	if code := Stale(env, StaleOptions{Repo: root, NoLost: true}); code != 2 {
		t.Fatalf("kod deposu bulunamazken stale exit = %d, 2 olmali: %s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "HATA:") {
		t.Errorf("net hata basilmali:\n%s", got)
	}
}

// ctx close bu oturumun güçlü adayını karar beklerken gösterir; çıkış kodu
// değişmez (yalnız rapor).
func TestCloseShowsSessionStale(t *testing.T) {
	root, code, _, t0 := staleArea(t)
	writeFile(t, filepath.Join(code, "app", "kesif.py"), "def yeni_fonk():\n    return 2\n")
	gitOK(t, code, "add", "-A")
	gitAt(t, code, t0.Add(time.Hour), "commit", "-qm", "kesif degisti")

	env, out, _ := testEnv()
	if code := Close(env, CloseOptions{Repo: root}); code != 1 {
		t.Fatalf("kararsız close exit = %d, 1 olmalı", code)
	}
	if got := out.String(); !strings.Contains(got, "BAYAT OLABILIR") || !strings.Contains(got, "facts/kesif.md") {
		t.Errorf("close bayat adayı göstermeli:\n%s", got)
	}
	env2, out2, _ := testEnv()
	if code := Close(env2, CloseOptions{Repo: root, None: true, NoneReason: "deneme"}); code != 0 {
		t.Fatalf("kararlı close exit = %d: %s", code, out2.String())
	}
	// Karar kaydedildi: pencere artık bu andan başlar.
	if out := runStale(t, StaleOptions{Repo: root}); !strings.Contains(out, "bayat aday yok") {
		t.Errorf("karardan sonra oturum penceresi boş olmalı:\n%s", out)
	}
}
