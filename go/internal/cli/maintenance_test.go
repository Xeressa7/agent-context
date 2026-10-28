package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// Bakım raporu: günlüğe dönmüş not üstte, düzenli not aday değil, Tarihçe'deki
// tarih ve geri-alma sayılmaz. Hiçbir dosya yazılmaz.
func TestMaintenanceRanksLogLikeNotes(t *testing.T) {
	ctx, proj := indexArea(t)
	mem := ctx.MemoryPath
	logLike := "---\ntitle: g\ndescription: d\n---\n\n## Ödeme ucu — UYGULANDI 2026-09-08\n\nx\n\n" +
		"## Kararlar (2026-10-04)\n\naynı seviye serbest (eski engel kaldırıldı)\n"
	layered := "---\ntitle: l\ndescription: d\n---\n\n## Geçerli\n\naynı seviye serbest; `superseded_by` kullanılmaz.\n\n" +
		"## Tarihçe\n\n- 2026-10-13: engel kaldırıldı (ürün sahibi)\n\n### UYGULANDI 2026-09-08\n"
	writeFile(t, filepath.Join(mem, "decisions", "gunluk.md"), logLike)
	writeFile(t, filepath.Join(mem, "decisions", "duzenli.md"), layered)
	before := readFile(t, filepath.Join(mem, "decisions", "gunluk.md"))

	env, out, _ := testEnv()
	if code := Maintenance(env, MaintenanceOptions{Repo: proj, Top: 10}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	got := out.String()
	for _, want := range []string{"1 tanesi `## Geçerli`", "decisions/gunluk.md", "tarihli/durum basligi 2",
		"geri-alma ifadesi 1", "Geçerli yok"} {
		if !strings.Contains(got, want) {
			t.Errorf("rapor %q icermiyor:\n%s", want, got)
		}
	}
	if strings.Contains(got, "duzenli.md") {
		t.Errorf("Geçerli/Tarihçe düzenindeki not aday olmamali:\n%s", got)
	}
	if readFile(t, filepath.Join(mem, "decisions", "gunluk.md")) != before {
		t.Error("bakim salt okunur olmali")
	}
}

// Arama varsayılan olarak Tarihçe'yi saymaz; --history sayar.
func TestSearchSkipsHistoryByDefault(t *testing.T) {
	ctx, proj := indexArea(t)
	writeFile(t, filepath.Join(ctx.MemoryPath, "decisions", "seviye.md"),
		"---\ntitle: Seviye talebi\ndescription: d\n---\n\n## Geçerli\n\nserbest\n\n"+
			"## Tarihçe\n\n- 2026-10-04: zorlukengeli vardi\n")

	env, out, _ := testEnv()
	Search(env, SearchOptions{Repo: proj, Query: "zorlukengeli", Top: 5})
	if strings.Contains(out.String(), "seviye.md") {
		t.Errorf("tarihcedeki sozcuk varsayilan aramada bulunmamali:\n%s", out.String())
	}
	env2, out2, _ := testEnv()
	Search(env2, SearchOptions{Repo: proj, Query: "zorlukengeli", Top: 5, History: true})
	if !strings.Contains(out2.String(), "seviye.md") {
		t.Errorf("--history ile bulunmali:\n%s", out2.String())
	}
}

// Kalıcı notta iş durumu ("henüz yok", "yapılacak") aday sayılır; Tarihçe'deki
// sayılmaz; audit_skip ile bilerek gelecek anlatan not (fikir havuzu) dışarıda.
func TestMaintenanceFlagsPendingState(t *testing.T) {
	ctx, proj := indexArea(t)
	mem := ctx.MemoryPath
	writeFile(t, filepath.Join(mem, "ctx.yaml"), "audit_skip: [decisions/havuz.md]\n")
	pending := "---\ntitle: p\ndescription: d\n---\n\n## Geçerli\n\n- Uç henüz yok.\n- Ekran yapılacak.\n" +
		"- Onay bekliyor.\n\n## Tarihçe\n\n- 2026-10-01: henüz yok idi\n"
	writeFile(t, filepath.Join(mem, "facts", "durumlu.md"), pending)
	writeFile(t, filepath.Join(mem, "decisions", "havuz.md"), pending)

	env, out, _ := testEnv()
	if code := Maintenance(env, MaintenanceOptions{Repo: proj, Top: 10}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	got := out.String()
	if !strings.Contains(got, "facts/durumlu.md") || !strings.Contains(got, "durum ifadesi 3") {
		t.Errorf("Geçerli'deki 3 durum ifadesi sayilmali (Tarihçe'deki degil):\n%s", got)
	}
	if strings.Contains(got, "havuz.md") {
		t.Errorf("audit_skip'teki not raporda olmamali:\n%s", got)
	}
}
