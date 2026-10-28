package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// Durum dosyası hijyeni: karar yalnız silinecek bir maddede kalmasın, CURRENT.md
// tur sınırını aşmasın, durum dosyasındaki bağlar ve nottaki task yolu çözülsün.

func hygieneArea(t *testing.T, config string) string {
	t.Helper()
	mem := validArea(t)
	if config != "" {
		writeFile(t, filepath.Join(mem, "ctx.yaml"), config)
	}
	writeFile(t, filepath.Join(mem, "decisions", "karar-notu.md"), validNote("Karar notu", "status: active\n"))
	return mem
}

func checkOrFail(t *testing.T, mem string) map[string][]string {
	t.Helper()
	fs, err := Check(mem, false)
	if err != nil {
		t.Fatal(err)
	}
	return findingsByPath(fs)
}

func TestDecisionInStateFileNeedsNoteLink(t *testing.T) {
	mem := hygieneArea(t, "decision_markers: [KARAR (sahip]\n")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n\n[is](is.md)\n")
	writeFile(t, filepath.Join(mem, "tasks", "is.md"),
		"# Is\n\n- **Bagsiz** — KARAR (sahip 2026-10-26): arkadas sunucuya girmez.\n  devam satiri\n"+
			"- **Bagli** — KARAR (sahip 2026-10-17, [[karar-notu]]): yayinda kurulur.\n"+
			"- **Alt madde bagi** — KARAR (sahip 2026-10-18):\n  ayrinti [[karar-notu]]\n"+
			"- **Bilinmeyen bag** — KARAR (sahip 2026-10-19, [[yok-boyle-not]])\n")
	got := checkOrFail(t, mem)
	if msgs := got["tasks/is.md:3"]; len(msgs) != 1 || !strings.HasPrefix(msgs[0], "hata: karar yalniz durum dosyasinda") {
		t.Errorf("bagsiz karar yakalanmadi: %v", got)
	}
	if _, ok := got["tasks/is.md:5"]; ok {
		t.Errorf("bagli karar hata verdi: %v", got["tasks/is.md:5"])
	}
	if _, ok := got["tasks/is.md:6"]; ok {
		t.Errorf("girintili devam satirindaki bag sayilmadi: %v", got["tasks/is.md:6"])
	}
	if msgs := got["tasks/is.md:8"]; len(msgs) != 1 {
		t.Errorf("cozulmeyen bag karari kurtarmamali: %v", got)
	}
	if msgs := got["tasks/is.md"]; len(msgs) != 1 || !strings.Contains(msgs[0], "[[yok-boyle-not]]") {
		t.Errorf("durum dosyasindaki kirik wiki-link uyarilmadi: %v", got)
	}
}

func TestDecisionMarkersAreOptIn(t *testing.T) {
	mem := hygieneArea(t, "")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# Tur: 1\n\n- KARAR (sahip): bagsiz\n")
	for path, msgs := range checkOrFail(t, mem) {
		for _, m := range msgs {
			if strings.Contains(m, "karar yalniz") {
				t.Errorf("ayar yokken kapi calisti: %s %s", path, m)
			}
		}
	}
}

func TestCurrentTourLimit(t *testing.T) {
	mem := hygieneArea(t, "current_max_tours: 2\n")
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"),
		"# Tur: 3\n\nx\n\n# Tur: 2\n\ny\n\n# Tur: 1\n\nz\n")
	if msgs := checkOrFail(t, mem)[currentRel]; len(msgs) != 1 || !strings.Contains(msgs[0], "3 tur blogu var, en cok 2") {
		t.Errorf("tur siniri asimi yakalanmadi: %v", msgs)
	}
	writeFile(t, filepath.Join(mem, "sessions", "CURRENT.md"), "# Tur: 2\n\ny\n\n# Tur: 1\n\nz\n")
	if msgs := checkOrFail(t, mem)[currentRel]; len(msgs) != 0 {
		t.Errorf("sinirdaki dosya hata verdi: %v", msgs)
	}
}

func TestDeadTaskFileReference(t *testing.T) {
	mem := hygieneArea(t, "")
	writeFile(t, filepath.Join(mem, "tasks", "OPEN.md"), "# acik\n\n[canli](canli.md)\n")
	writeFile(t, filepath.Join(mem, "tasks", "canli.md"), "# Canli\n")
	writeFile(t, filepath.Join(mem, "facts", "ref.md"), validNote("Ref", "status: active\n")+
		"\nIs `tasks/canli.md` ve `tasks/silinen-dosya` ve sablon `tasks/bulgu-<tarih>.md`.\n\n"+
		"## Tarihçe\n\n- eskiden `tasks/eski-dosya.md`\n")
	got := checkOrFail(t, mem)["facts/ref.md"]
	if len(got) != 1 || !strings.Contains(got[0], "tasks/silinen-dosya") {
		t.Errorf("yalniz Gecerli metindeki olu task yolu uyarilmali: %v", got)
	}
}
