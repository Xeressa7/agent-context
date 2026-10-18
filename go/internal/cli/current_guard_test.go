package cli

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// CURRENT.md kapısı: paralel oturumun ezdiği tur bloğu commit'e giremez;
// en eski uçtan budama ve kendi bloğunu düzenleme serbesttir.

func tour(n, body string) string {
	return "# Tur: 2026-10-18 (" + n + ") — is " + n + "\n\n## Ne degisti\n\n- " + body +
		" satiri bir\n- " + body + " satiri iki\n\n## Durum\n\n- " + body + " commit'li\n\n"
}

func TestOverwrittenTours(t *testing.T) {
	a, b, x1, x2 := tour("80", "A"), tour("81", "B"), tour("79", "X1"), tour("78", "X2")
	cases := []struct {
		name          string
		before, after string
		want          []string
	}{
		// B eski kopyadan (X1 X2) yazdı; A'nın bloğu HEAD'de üstteydi.
		{"ezilme", a + x1 + x2, b + x1 + x2, []string{"# Tur: 2026-10-18 (80) — is 80"}},
		{"ezilme + budama", a + x1 + x2, b + x1, []string{"# Tur: 2026-10-18 (80) — is 80"}},
		{"yeni tur eklendi", a + x1, b + a + x1, nil},
		{"degismedi", a + x1, a + x1, nil},
		{"en eski uctan budama", a + x1 + x2, b + a, nil},
		{"hepsini yeniden yazma", a + x1, b, nil},
		{"kendi basligini buyuttu", a + x1,
			strings.Replace(a, "— is 80", "— is 80 · pushlu", 1) + x1, nil},
		// Sona ekleyen proje: budama üstten, ezilme alttan olur.
		{"sona ekleyen budama", x2 + x1 + a, x1 + a + b, nil},
		{"sona ekleyen ezilme", x2 + x1 + a, x2 + x1 + b, []string{"# Tur: 2026-10-18 (80) — is 80"}},
		{"tur yok", "# Nerede kaldik\n", "# Nerede kaldik\n", nil},
	}
	for _, c := range cases {
		if got := overwrittenTours(c.before, c.after); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, beklenen %v", c.name, got, c.want)
		}
	}
}

// Gerçek git deposunda HEAD ↔ index: pre-commit'in gördüğü tam yol.
func currentRepo(t *testing.T, headCurrent string) string {
	t.Helper()
	mem := validArea(t)
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), headCurrent)
	gitOK(t, mem, "init", "-q")
	gitOK(t, mem, "add", "-A")
	gitOK(t, mem, "commit", "-q", "-m", "ilk")
	return mem
}

func stageCurrent(t *testing.T, mem, text string) {
	t.Helper()
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), text)
	gitOK(t, mem, "add", "sessions/CURRENT.md")
}

func TestCurrentGuardInRepo(t *testing.T) {
	a, b, x1, x2 := tour("80", "A"), tour("81", "B"), tour("79", "X1"), tour("78", "X2")
	t.Setenv(currentPruneEnv, "")

	t.Run("ezilen blok hata verir", func(t *testing.T) {
		mem := currentRepo(t, a+x1+x2)
		stageCurrent(t, mem, b+x1+x2)
		fs, _ := Check(mem, false)
		if !containsMsg(fs, "(80)") || !containsMsg(fs, "git show HEAD:sessions/CURRENT.md") ||
			!containsMsg(fs, currentPruneEnv+"=1") {
			t.Fatalf("kaybolan baslik, geri getirme ve kacis yazilmali: %v", fs)
		}
		code := Validate(Env{Out: &strings.Builder{}, Err: &strings.Builder{}},
			ValidateOptions{Memory: mem})
		if code != 1 {
			t.Errorf("validate cikis kodu %d, beklenen 1 (pre-commit durmali)", code)
		}
	})

	t.Run("eklenen ya da degismeyen temiz", func(t *testing.T) {
		mem := currentRepo(t, a+x1)
		if fs, _ := Check(mem, false); len(fs) != 0 {
			t.Fatalf("degismeyen: %v", fs)
		}
		stageCurrent(t, mem, b+a)
		if fs, _ := Check(mem, false); len(fs) != 0 {
			t.Fatalf("ekleme + en eski budama: %v", fs)
		}
	})

	t.Run("kacisla temiz", func(t *testing.T) {
		mem := currentRepo(t, a+x1+x2)
		stageCurrent(t, mem, b+x1+x2)
		t.Setenv(currentPruneEnv, "1")
		if fs, _ := Check(mem, false); len(fs) != 0 {
			t.Fatalf("kacis: %v", fs)
		}
	})

	t.Run("arsive tasinan temiz", func(t *testing.T) {
		mem := currentRepo(t, a+x1+x2)
		stageCurrent(t, mem, x1+x2)
		writeFile(t, filepath.Join(mem, "sessions", "ARSIV.md"), a)
		gitOK(t, mem, "add", "sessions/ARSIV.md")
		if fs, _ := Check(mem, false); len(fs) != 0 {
			t.Fatalf("arsive tasinan: %v", fs)
		}
	})

	t.Run("git deposu olmayan hafiza sessiz", func(t *testing.T) {
		mem := validArea(t)
		if fs, _ := Check(mem, false); len(fs) != 0 {
			t.Fatalf("git yok: %v", fs)
		}
	})
}
