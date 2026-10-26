package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
