package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Doctor kurulum sağlığına bakar, notlara değil (onlar Check'in işi).
// Uyarılar çıkışı BOZMAZ — kırmızıda kalan sağlık kontrolü okunmaz olur.

func doctorArea(t *testing.T, manifest string) string {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	mem := filepath.Join(root, "mem")
	writeFile(t, filepath.Join(proj, "context.yaml"), manifest)
	writeFile(t, filepath.Join(mem, "README.md"), "# h\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# devam\n")
	return proj
}

const doctorManifest = "version: 1\nproject: p\nmemory_path: ../mem\nrole: current\n"

func TestDoctorHealthy(t *testing.T) {
	env, out, _ := testEnv()
	repo := doctorArea(t, doctorManifest)
	if code := Doctor(env, repo); code != 0 {
		t.Fatalf("exit = %d:\n%s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "dogrulamadan gecti") {
		t.Errorf("çıktı %q", got)
	}
}

// Kapsam alanı `scope`'tur (init şablonu onu yazar); emekli `role` yalnız geri
// uyum için kabul edilir. İkisi de yoksa kurulum eksiktir.
func TestDoctorScopeField(t *testing.T) {
	for _, c := range []struct {
		ad, alan string
		kod      int
	}{
		{"scope", "scope: [current]\n", 0},
		{"emekli role", "role: current\n", 0},
		{"hicbiri", "", 1},
	} {
		env, out, _ := testEnv()
		repo := doctorArea(t, "version: 1\nproject: p\nmemory_path: ../mem\n"+c.alan)
		if code := Doctor(env, repo); code != c.kod {
			t.Errorf("%s: exit = %d, %d olmalı:\n%s", c.ad, code, c.kod, out.String())
		}
	}
}

// Mutlak memory_path olduğu gibi kullanılır; manifest dizinine eklenmez.
func TestDoctorAbsoluteMemoryPath(t *testing.T) {
	env, out, _ := testEnv()
	repo := doctorArea(t, doctorManifest)
	mem := filepath.Join(filepath.Dir(repo), "mem")
	writeFile(t, filepath.Join(repo, "context.yaml"),
		"version: 1\nproject: p\nmemory_path: "+filepath.ToSlash(mem)+"\nscope: [current]\n")
	if code := Doctor(env, repo); code != 0 {
		t.Fatalf("mutlak yol çözülmeli, exit = %d:\n%s", code, out.String())
	}
}

func TestDoctorNoManifest(t *testing.T) {
	env, out, _ := testEnv()
	if code := Doctor(env, t.TempDir()); code != 1 {
		t.Errorf("manifestsiz exit = %d, 1 olmalı", code)
	} else if !strings.Contains(out.String(), "context.yaml bulundu (None)") &&
		!strings.Contains(out.String(), "bulundu") {
		t.Errorf("çıktı %q", out.String())
	}
}

func TestDoctorManualWarnsWithoutFailing(t *testing.T) {
	env, out, _ := testEnv()
	repo := doctorArea(t, doctorManifest+"auto_index: false\n")
	if code := Doctor(env, repo); code != 0 {
		t.Fatalf("uyarı çıkışı bozmamalı, exit = %d:\n%s", code, out.String())
	}
	if got := out.String(); !strings.Contains(got, "otomatik harita kapalı") {
		t.Errorf("manuel uyarısı beklenir:\n%s", got)
	}
}

func TestDoctorReportsUnknownPIIProfile(t *testing.T) {
	env, out, _ := testEnv()
	repo := doctorArea(t, doctorManifest)
	mem := filepath.Join(filepath.Dir(repo), "mem")
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "pii_profiles: [typo]\n")
	if code := Doctor(env, repo); code != 1 {
		t.Errorf("bilinmeyen pii_profiles hatasi exit 1 olmali, got %d:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "bilinmeyen pii_profiles: typo") {
		t.Errorf("doctor bilinmeyen profili gostermeli:\n%s", out.String())
	}
}

func TestPendingIgnoredGitChecksExistingFiles(t *testing.T) {
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/*\n!sessions/.pending/raw.md\n")
	writeFile(t, filepath.Join(mem, "sessions", ".pending", "raw.md"), "x\n")
	if pendingIgnored(mem) {
		t.Error("izlenen raw.md varken pending ignored sayilmamali")
	}

	mem2 := t.TempDir()
	gitOK(t, mem2, "init", "--quiet")
	writeFile(t, filepath.Join(mem2, ".gitignore"), "sessions/.pending/\n")
	writeFile(t, filepath.Join(mem2, "sessions", ".pending", "raw.md"), "x\n")
	if !pendingIgnored(mem2) {
		t.Error("yalniz sessions/.pending/ hepsini ignore ederse true olmali")
	}
}

func TestGitignoreIgnoresPendingWildcardNegation(t *testing.T) {
	if gitignoreIgnoresPending("sessions/.pending/\n!sessions/.pending*\n") {
		t.Error("wildcard negasyon ignored iddiasini iptal etmeli")
	}
	if !gitignoreIgnoresPending("sessions/.pending/\n") {
		t.Error("yalniz sessions/.pending/ -> true olmali")
	}
	if !gitignoreIgnoresPending("sessions/.pending/\n!baska/sey\n") {
		t.Error("alakasiz negasyon pending'i acmamali")
	}
	if gitignoreIgnoresPending("sessions/.pending/\n!*.md\n") {
		t.Error("taban-adi wildcard negasyon (.md) .pending altindaki dosyayi acabilir")
	}
}

func TestPendingIgnoredMarkdownProbeAndNegation(t *testing.T) {
	// Uzantisiz prob ignored gorunuyordu; .md dokumleri ise disarida.
	t.Run("md-prob", func(t *testing.T) {
		mem := t.TempDir()
		gitOK(t, mem, "init", "--quiet")
		writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/*\n!sessions/.pending/*.md\n")
		if pendingIgnored(mem) {
			t.Error("sessions/.pending/* + !sessions/.pending/*.md: .md probu ignored olmamali")
		}
	})
	t.Run("mevcut-dosya-negasyonu", func(t *testing.T) {
		mem := t.TempDir()
		gitOK(t, mem, "init", "--quiet")
		writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/*\n!sessions/.pending/raw.md\n")
		writeFile(t, filepath.Join(mem, "sessions", ".pending", "raw.md"), "x\n")
		if pendingIgnored(mem) {
			t.Error("izlenebilir raw.md varken pending ignored sayilmamali")
		}
	})
	t.Run("fallback-wildcard", func(t *testing.T) {
		mem := t.TempDir()
		writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/\n!*.md\n")
		if pendingIgnored(mem) {
			t.Error("git yokken !*.md muhafazakar false olmali")
		}
	})
}

func TestPendingIgnoredGitFailureWithDotGitIsConservative(t *testing.T) {
	if isWindows() {
		t.Skip("PATH ile git gizleme POSIX")
	}
	mem := t.TempDir()
	gitOK(t, mem, "init", "--quiet")
	writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/\n")
	t.Setenv("PATH", "")
	if pendingIgnored(mem) {
		t.Error("git yokken .git varsa belirsizlik guvenli tarafta false olmali")
	}
}

func TestPendingIgnoredFallbackWildcardDirect(t *testing.T) {
	if gitignoreIgnoresPending("sessions/.pending/\n!*.md\n") {
		t.Error("fallback parser !*.md icin false donmeli")
	}
}

func TestPendingIgnoredHonorsNegation(t *testing.T) {
	mem := t.TempDir()
	writeFile(t, filepath.Join(mem, ".gitignore"), "sessions/.pending/\n!sessions/.pending/raw\n")
	if pendingIgnored(mem) {
		t.Error("sonradan gelen negasyon onceki eslesmeyi iptal etmeli")
	}
	mem2 := t.TempDir()
	writeFile(t, filepath.Join(mem2, ".gitignore"), "sessions/.pending/\n")
	if !pendingIgnored(mem2) {
		t.Error("yalniz sessions/.pending/ -> true olmali")
	}

	repo := doctorArea(t, doctorManifest)
	writeFile(t, filepath.Join(filepath.Dir(repo), "mem", ".gitignore"),
		"sessions/.pending/\n!sessions/.pending/raw\n")
	env, out, _ := testEnv()
	if code := Doctor(env, repo); code != 0 {
		t.Fatalf("exit = %d:\\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "git disi degil") {
		t.Errorf("negasyon uyarisi beklenir:\\n%s", out.String())
	}
}

func TestDoctorNotesValidationErrorFails(t *testing.T) {
	if isWindows() {
		t.Skip("chmod izinleri Windows'ta uygulanmaz")
	}
	// Proje dali: WalkNotes/Check hatasi yutulmaz.
	repo := doctorArea(t, doctorManifest)
	facts := filepath.Join(filepath.Dir(repo), "mem", "facts")
	writeFile(t, filepath.Join(facts, "n.md"),
		"---\ntitle: N\ndescription: x\nstatus: active\nupdated: 2026-08-13\n---\n\ngovde\n")
	if err := os.Chmod(facts, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(facts, 0o755) })
	env, out, _ := testEnv()
	if code := Doctor(env, repo); code != 1 {
		t.Errorf("okunamayan not: exit = %d, 1 olmali:\\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "notlar dogrulanamadi") {
		t.Errorf("dogrulama hatasi basilmali:\\n%s", out.String())
	}

	// Genel katman dali.
	home, mem := globalHome(t)
	gfacts := filepath.Join(mem, "facts")
	if err := os.Chmod(gfacts, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gfacts, 0o755) })
	env2, out2, _ := testEnv()
	if code := Doctor(env2, home); code != 1 {
		t.Errorf("genel dal: exit = %d, 1 olmali:\\n%s", code, out2.String())
	}
	if !strings.Contains(out2.String(), "notlar dogrulanamadi") {
		t.Errorf("genel dalda dogrulama hatasi basilmali:\\n%s", out2.String())
	}
}

func TestStaleBinaryMessagePlatformTarget(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	root := filepath.Join(home, ".agent-context")
	name := "ctx.bin"
	if runtime.GOOS == "windows" {
		name = "ctx.exe"
	}
	bin := filepath.Join(root, "bin", name)
	writeFile(t, bin, "x")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(bin, old, old); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "go.mod"), "module x\n")
	lines := staleBinary()
	if len(lines) == 0 {
		t.Fatal("bayat binary bildirilmeli")
	}
	if want := "bin/" + name; !strings.Contains(lines[0], want) {
		t.Errorf("mesaj %q platform hedefi %q icermeli: %s", want, name, lines[0])
	}
}

func TestDoctorMissingTargetWarns(t *testing.T) {
	env, out, _ := testEnv()
	repo := doctorArea(t, doctorManifest)
	if code := Doctor(env, repo); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	// AGENTS.md yok: varsayılan hedef uyarı üretir, hata değil.
	if got := out.String(); !strings.Contains(got, "index hedefi yok") {
		t.Errorf("hedef uyarısı beklenir:\n%s", got)
	}
}
